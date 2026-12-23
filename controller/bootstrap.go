package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5"
)

const vaultURL = "https://127.0.0.1:8200"
const scratch = "/tmp/lab"
const sa = "/var/run/secrets/kubernetes.io/serviceaccount/"
const generated = "^ld_[a-z0-9]{16}$"

type object = map[string]any
type identity struct {
	User     string `json:"username"`
	Password string `json:"password"`
}
type response struct {
	Root string   `json:"root_token"`
	Keys []string `json:"keys"`
	Auth struct {
		Token string `json:"client_token"`
	} `json:"auth"`
	Data  identity `json:"data"`
	Lease string   `json:"lease_id"`
}

func certificates() {
	key := must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))
	cert := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "loopback"},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:   time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, IsCA: true, BasicConstraintsValid: true,
	}
	der := must(x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key))
	write := func(name, kind string, data []byte) {
		check(os.WriteFile(name, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: data}), 0600))
	}
	write("tls.pem", "CERTIFICATE", der)
	write("key.pem", "EC PRIVATE KEY", must(x509.MarshalECPrivateKey(key)))
	roots := x509.NewCertPool()
	roots.AddCert(must(x509.ParseCertificate(der)))
	client.Transport = &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}
}

func child(bin string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, bin, args...)
	check(cmd.Start())
	return cmd
}

func connect(id identity) (*pgx.Conn, error) {
	cfg := must(pgx.ParseConfig("host=127.0.0.1 dbname=postgres sslmode=disable connect_timeout=3"))
	cfg.User = id.User
	cfg.Password = id.Password
	return pgx.ConnectConfig(ctx, cfg)
}

func database() (identity, identity) {
	phase = "initialize postgres"
	check(exec.CommandContext(ctx, "initdb", "-D", "data", "-U", "postgres", "--auth-local=trust", "--auth-host=scram-sha-256", "--no-locale", "-E", "UTF8").Run())
	child("postgres", "-D", "data", "-k", scratch, "-h", "127.0.0.1", "-c", "log_statement=none", "-c", "log_min_error_statement=panic")
	var admin *pgx.Conn
	until(15*time.Second, func() bool {
		var err error
		admin, err = pgx.Connect(ctx, "host="+scratch+" user=postgres dbname=postgres")
		return err == nil
	})
	defer admin.Close(ctx)
	issuer, operator := identity{"issuer", rand.Text()}, identity{"operator", rand.Text()}
	// rand.Text contains only base32 characters. PostgreSQL utility statements do not bind password parameters.
	_, err := admin.Exec(ctx, `CREATE ROLE issuer LOGIN CREATEROLE PASSWORD '`+issuer.Password+`';
 CREATE ROLE operator LOGIN PASSWORD '`+operator.Password+`';`+schema)
	check(err)
	return issuer, operator
}

func startVault() *exec.Cmd {
	phase = "start vault"
	certificates()
	cfg := object{
		"disable_mlock": true, "api_addr": vaultURL,
		"storage": object{"file": object{"path": scratch + "/store"}},
		"listener": object{"tcp": object{
			"address": "127.0.0.1:8200", "tls_cert_file": "tls.pem",
			"tls_key_file": "key.pem", "tls_min_version": "tls12",
		}},
	}
	check(os.WriteFile("vault.json", must(json.Marshal(cfg)), 0600))
	process := child("vault", "server", "-config=vault.json")
	until(15*time.Second, func() bool { return status(vaultURL+"/v1/sys/init") == 200 })
	return process
}

func bootstrap(issuer identity) (string, string) {
	phase = "initialize vault"
	init := vault("", "sys/init", object{"secret_shares": 1, "secret_threshold": 1})
	root := init.Root
	put := func(path string, data object) response { return vault(root, path, data) }
	put("sys/unseal", object{"key": init.Keys[0]})
	put("sys/mounts/database", object{"type": "database"})
	put("database/config/lab", object{
		"plugin_name":       "postgresql-database-plugin",
		"allowed_roles":     "app,probe",
		"connection_url":    "postgresql://{{username}}:{{password}}@127.0.0.1:5432/postgres?sslmode=disable",
		"username":          issuer.User,
		"password":          issuer.Password,
		"username_template": "ld_{{random 16 | lowercase}}",
	})
	for role, ttl := range map[string]string{"app": "9s", "probe": "90s"} {
		put("database/roles/"+role, object{
			"db_name":               "lab",
			"creation_statements":   []string{`CREATE ROLE "{{name}}" WITH LOGIN PASSWORD '{{password}}' VALID UNTIL '{{expiration}}'; GRANT reader TO "{{name}}";`},
			"revocation_statements": []string{`ALTER ROLE "{{name}}" NOLOGIN;`},
			"default_ttl":           ttl,
			"max_ttl":               "120s",
		})
	}
	for role, policy := range map[string]string{
		"rotation": `path "database/creds/app" { capabilities=["read"] }
 path "sys/leases/renew/database/creds/app/*" { capabilities=["update"] }
 path "sys/leases/revoke/database/creds/app/*" { capabilities=["update"] }`,
		"probe": `path "database/creds/probe" { capabilities=["read"] }
 path "sys/leases/revoke/database/creds/probe/*" { capabilities=["update"] }`,
	} {
		put("sys/policies/acl/"+role, object{"policy": policy})
	}
	mint := func(policy string) string {
		return put("auth/token/create-orphan", object{"policies": []string{policy}, "no_default_policy": true, "ttl": "3m"}).Auth.Token
	}
	var app string
	if os.Getenv("LAB_K8S") == "1" {
		phase = "configure kubernetes auth"
		put("sys/auth/kubernetes", object{"type": "kubernetes"})
		put("auth/kubernetes/config", object{
			"kubernetes_host": "https://kubernetes.default.svc:443",
			"kubernetes_ca_cert": string(must(os.ReadFile(filepath.Join(sa,
				"ca.crt")))),
		})
		put("auth/kubernetes/role/service", object{
			"bound_service_account_names": "rotation",
			"bound_service_account_namespaces": string(must(os.ReadFile(filepath.Join(sa,
				"namespace")))),
			"audience":                "rotation",
			"token_policies":          "rotation",
			"token_no_default_policy": true,
			"token_ttl":               "3m",
		})
	} else {
		app = mint("rotation")
	}
	probe := mint("probe")
	put("auth/token/revoke-self", object{})
	denied(root, "database/creds/app")
	denied(probe, "database/creds/app")
	return probe, app
}

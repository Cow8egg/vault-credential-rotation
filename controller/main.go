// Command controller runs the disposable database and lease experiment.
// All output is restricted to fixed labels, elapsed times and aggregate counters.
package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

//go:embed schema.sql
var schema string

var (
	ctx    context.Context
	phase  string
	client = &http.Client{Timeout: 4 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	start  = time.Now()
)

const service = "http://127.0.0.1:8080/"

func must[T any](v T, err error) T { check(err); return v }
func check(err error) {
	if err != nil {
		panic("operation failed")
	}
}
func require(ok bool) {
	if !ok {
		panic("unexpected result")
	}
}
func logf(format string, args ...any) {
	fmt.Printf("+%06dms ", time.Since(start).Milliseconds())
	fmt.Printf(format+"\n", args...)
}
func until(limit time.Duration, ready func() bool) {
	end := time.Now().Add(limit)
	for !ready() {
		require(ctx.Err() == nil && time.Now().Before(end))
		time.Sleep(100 * time.Millisecond)
	}
}
func request(url, token string, data object) (int, []byte) {
	method := "GET"
	var body io.Reader
	if data != nil {
		method = "POST"
		body = bytes.NewReader(must(json.Marshal(data)))
	}
	r := must(http.NewRequestWithContext(ctx, method, url, body))
	if token != "" {
		r.Header.Set("X-Vault-Token", token)
	}
	res, err := client.Do(r)
	if err != nil {
		return 0, nil
	}
	defer res.Body.Close()
	return res.StatusCode, must(io.ReadAll(io.LimitReader(res.Body, 65536)))
}
func status(url string) int { code, _ := request(url, "", nil); return code }
func vault(token, path string, data object) response {
	code, b := request(vaultURL+"/v1/"+path, token, data)
	if code != 200 && code != 204 {
		logf("vault endpoint=%s status=%d", strings.Split(path, "/")[0], code)
		panic("vault")
	}
	var res response
	if len(b) > 0 {
		check(json.Unmarshal(b, &res))
	}
	return res
}
func denied(token, path string) {
	code, _ := request(vaultURL+"/v1/"+path, token, nil)
	require(code == 403)
}

func sqlState(err error, state string) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == state
}
func read(c *pgx.Conn) error {
	var n int
	err := c.QueryRow(ctx, "SELECT n FROM sample").Scan(&n)
	if err == nil {
		require(n == 37)
	}
	return err
}

func probe(admin *pgx.Conn, token string, emergency bool) {
	phase = "issue and verify read-only grants"
	lease := vault(token, "database/creds/probe", nil)
	idle := must(connect(lease.Data))
	tx := must(connect(lease.Data))
	defer idle.Close(ctx)
	defer tx.Close(ctx)
	check(read(idle))
	_, err := idle.Exec(ctx, "UPDATE sample SET n=0")
	require(sqlState(err, "42501"))
	_, err = admin.Exec(ctx, "SELECT retire($1,true)", lease.Data.User)
	require(sqlState(err, "P0001"))
	_, err = tx.Exec(ctx, "BEGIN")
	check(err)
	check(read(tx))
	phase = "revoke and verify fresh login"
	vault(token, "sys/leases/revoke/"+lease.Lease, object{"sync": true})
	since := time.Now()
	_, err = connect(lease.Data)
	require(sqlState(err, "28000"))
	logf("revoked emergency=%t select=allowed update=denied fresh=denied", emergency)
	if emergency {
		phase = "emergency role isolation"
		var killed int
		check(admin.QueryRow(ctx, "SELECT retire($1,true)", lease.Data.User).Scan(&killed))
		require(killed == 2)
		require(read(idle) != nil && read(tx) != nil && idle.IsClosed() && tx.IsClosed())
		require(status(service+"read") == 200)
		logf("idle=terminated transaction=aborted aborted_work=1 containment_observed_ms=%d other_role=healthy", time.Since(since).Milliseconds())
	} else {
		phase = "observe residual access"
		time.Sleep(1200 * time.Millisecond)
		check(read(idle))
		check(read(tx))
		_, err = tx.Exec(ctx, "COMMIT")
		check(err)
		logf("idle=allowed transaction=committed aborted_work=0 exposure_lower_bound_ms=%d", time.Since(since).Milliseconds())
	}
}

func app(action string) int { code, _ := request(service+action, "", object{}); return code }
func rotation(admin *pgx.Conn) {
	phase = "swap"
	// Hold one borrower until after both database identities are visible.
	const active = "SELECT DISTINCT usename FROM pg_stat_activity WHERE usename ~ $1"
	sessions := func() []string {
		rows := must(admin.Query(ctx, active, generated))
		return must(pgx.CollectRows(rows, pgx.RowTo[string]))
	}
	before := sessions()
	require(len(before) == 1)
	held := make(chan int, 1)
	go func() { held <- status(service + "hold") }()
	until(2*time.Second, func() bool { return status(service+"busy") == 200 })
	done := make(chan int, 1)
	go func() { done <- app("swap") }()
	until(2*time.Second, func() bool { return len(sessions()) == 2 })
	require(status(service+"release") == 200)
	require(status(service+"read") == 200)
	require(<-held == 200 && <-done == 200)
	until(2*time.Second, func() bool { return len(sessions()) == 1 })
	require(sessions()[0] != before[0] && status(service+"read") == 200)
	logf("swap requests=3 failed=0 overlap=true transaction=committed")
}

func cleanup(admin *pgx.Conn) {
	phase = "retire disabled roles"
	names := func() []string {
		rows := must(admin.Query(ctx, "SELECT rolname FROM pg_roles WHERE rolname ~ $1", generated))
		return must(pgx.CollectRows(rows, pgx.RowTo[string]))
	}
	until(20*time.Second, func() bool {
		var n int
		check(admin.QueryRow(ctx, "SELECT count(*) FROM pg_roles WHERE rolname ~ $1 AND rolcanlogin", generated).Scan(&n))
		return n == 0
	})
	roles := names()
	require(len(roles) >= 7)
	for _, name := range roles {
		_, err := admin.Exec(ctx, "SELECT retire($1,false)", name)
		check(err)
	}
	require(len(names()) == 0)
	logf("disabled_roles_retired=%d orphaned_roles=0", len(roles))
}

func run() {
	phase = "prepare scratch"
	check(os.Mkdir(scratch, 0700))
	check(os.Chdir(scratch))
	issuer, operator := database()
	process := startVault()
	token, appToken := bootstrap(issuer)
	admin := must(connect(operator))
	defer admin.Close(ctx)
	require(sqlState(read(admin), "42501"))
	logf("root=revoked cross_role_read=denied operator_select=denied")
	phase = "authenticate service"
	// Only the two containers share this loopback namespace. Never publish this socket.
	listener := must(net.Listen("tcp", "127.0.0.1:8081"))
	server := http.Server{ReadHeaderTimeout: 2 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(append(must(os.ReadFile("tls.pem")), []byte(appToken)...))
	})}
	go func() { _ = server.Serve(listener) }()
	until(30*time.Second, func() bool { return status(service+"read") == 200 })
	check(server.Close())
	logf("authenticated kubernetes=%t", os.Getenv("LAB_K8S") == "1")
	probe(admin, token, false)
	probe(admin, token, true)
	phase = "password-only baseline"
	require(app("password") == 200)
	require(status(service+"read") == 503)
	require(app("swap") == 200 && status(service+"read") == 200)
	logf("password-only requests=1 failed=1 repair=swap")
	rotation(admin)
	phase = "lease renewal"
	require(app("renew") == 200)
	check(process.Process.Signal(syscall.SIGSTOP))
	logf("renewed=true vault=paused")
	phase = "outage"
	until(7*time.Second, func() bool { return status(service+"missed") == 200 })
	until(12*time.Second, func() bool { return status(service+"read") == 503 })
	logf("renewal=failed admission=refused")
	check(process.Process.Signal(syscall.SIGCONT))
	phase = "recover"
	until(15*time.Second, func() bool { return status(service+"read") == 200 })
	logf("vault=resumed automatic_recovery=true")
	require(app("close") == 200)
	cleanup(admin)
	logf("PASS")
}

func main() {
	defer func() {
		if recover() != nil {
			fmt.Println("FAIL at", phase)
			os.Exit(1)
		}
	}()
	base, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	var stop context.CancelFunc
	ctx, stop = signal.NotifyContext(base, syscall.SIGTERM, os.Interrupt)
	defer stop()
	run()
}

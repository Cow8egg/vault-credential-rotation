package drill;

import com.fasterxml.jackson.core.*;
import java.io.*;
import java.net.*;
import java.net.http.*;
import java.nio.charset.StandardCharsets;
import java.nio.file.*;
import java.security.KeyStore;
import java.security.cert.CertificateFactory;
import java.time.Duration;
import java.util.*;
import javax.net.ssl.*;

final class Vault {
  private static final JsonFactory JSON = new JsonFactory();
  private final HttpClient client;
  private String token;

  private static HttpRequest.Builder request(String url) {
    return HttpRequest.newBuilder(URI.create(url)).timeout(Duration.ofMillis(1200));
  }

  private static String bundle() throws Exception {
    try (var http = HttpClient.newHttpClient()) {
      for (int i = 0; i < 200; i++) {
        try {
          var result =
              http.send(
                  request("http://127.0.0.1:8081/").build(), HttpResponse.BodyHandlers.ofString());
          if (result.statusCode() == 200) return result.body();
        } catch (IOException unavailable) {
          /* The controller may still be starting. */
        }
        Thread.sleep(150);
      }
    }
    throw new IOException();
  }

  Vault() throws Exception {
    String[] parts = bundle().split("-----END CERTIFICATE-----\n", -1);
    var cert =
        CertificateFactory.getInstance("X.509")
            .generateCertificate(
                new ByteArrayInputStream(
                    (parts[0] + "-----END CERTIFICATE-----\n")
                        .getBytes(StandardCharsets.US_ASCII)));
    KeyStore store = KeyStore.getInstance(KeyStore.getDefaultType());
    store.load(null, null);
    store.setCertificateEntry("lab", cert);
    var trust = TrustManagerFactory.getInstance(TrustManagerFactory.getDefaultAlgorithm());
    trust.init(store);
    var ssl = SSLContext.getInstance("TLS");
    ssl.init(null, trust.getTrustManagers(), null);
    client = HttpClient.newBuilder().sslContext(ssl).connectTimeout(Duration.ofSeconds(1)).build();
    token = parts[1];
    if (token.isEmpty()) {
      var jwt = Files.readString(Path.of("/identity/token"));
      token =
          call("auth/kubernetes/login", Map.of("role", "service", "jwt", jwt)).get("client_token");
    }
  }

  private Map<String, String> call(String path, Map<String, String> body) throws Exception {
    var req = request("https://127.0.0.1:8200/v1/" + path);
    if (!token.isEmpty()) req.header("X-Vault-Token", token);
    if (body != null) {
      var bytes = new ByteArrayOutputStream();
      try (var gen = JSON.createGenerator(bytes)) {
        gen.writeStartObject();
        for (var entry : body.entrySet()) gen.writeStringField(entry.getKey(), entry.getValue());
        gen.writeEndObject();
      }
      req.POST(HttpRequest.BodyPublishers.ofByteArray(bytes.toByteArray()));
    }
    var res = client.send(req.build(), HttpResponse.BodyHandlers.ofInputStream());
    Map<String, String> fields = new HashMap<>();
    try (var stream = res.body()) {
      if (res.statusCode() == 204) return fields;
      if (res.statusCode() != 200) throw new IOException();
      try (var json = JSON.createParser(stream.readNBytes(65536))) {
        while (json.nextToken() != null) {
          if (json.currentToken().isScalarValue() && !json.hasToken(JsonToken.VALUE_NULL))
            fields.put(json.currentName(), json.getValueAsString());
        }
      }
    }
    return fields;
  }

  Map<String, String> issue() throws Exception {
    return call("database/creds/app", null);
  }

  long renew(String lease) throws Exception {
    return Long.parseLong(
        call("sys/leases/renew/" + checked(lease), Map.of("increment", "9s"))
            .get("lease_duration"));
  }

  private static String checked(String lease) throws IOException {
    if (!lease.matches("database/creds/app/[A-Za-z0-9_-]+")) throw new IOException();
    return lease;
  }

  void revoke(String lease) throws Exception {
    call("sys/leases/revoke/" + checked(lease), Map.of());
  }
}

package drill;

import com.sun.net.httpserver.*;
import com.zaxxer.hikari.*;
import java.net.*;
import java.sql.*;
import java.util.concurrent.*;
import java.util.concurrent.locks.*;

/** Loopback-only test service. The controller owns lifecycle and supplies trust material. */
public final class Service {
  private final Vault vault;
  private final ReentrantReadWriteLock gate = new ReentrantReadWriteLock(true);
  private HikariDataSource pool;
  private String lease;
  private volatile long expiry;
  private volatile boolean missed;
  private volatile boolean busy;
  private final CountDownLatch release = new CountDownLatch(1);

  private boolean stopped;

  private Service() throws Exception {
    vault = new Vault();
    replace(false);
  }

  static long deadline(long start, long ttl) {
    if (ttl < 2 || ttl > 120) throw new IllegalArgumentException();
    return start + TimeUnit.SECONDS.toNanos(ttl);
  }

  private static void query(HikariDataSource source) throws SQLException {
    try (var connection = source.getConnection();
        var statement = connection.createStatement();
        var result = statement.executeQuery("SELECT n FROM sample")) {
      if (!result.next() || result.getInt(1) != 37) throw new SQLException();
    }
  }

  private int read(boolean hold) {
    var lock = gate.readLock();
    lock.lock();
    try {
      if (stopped || System.nanoTime() - expiry >= 0) return 503;
      if (!hold) {
        query(pool);
      } else {
        try (var connection = pool.getConnection();
            var statement = connection.createStatement()) {
          connection.setAutoCommit(false);
          statement.execute("SELECT n FROM sample");
          busy = true;
          try {
            if (!release.await(3, TimeUnit.SECONDS)) return 503;
          } catch (InterruptedException interrupted) {
            Thread.currentThread().interrupt();
            return 503;
          }
          try (var result = statement.executeQuery("SELECT n FROM sample")) {
            if (!result.next() || result.getInt(1) != 37) throw new SQLException();
          }
          connection.commit();
        } finally {
          busy = false;
        }
      }
      return 200;
    } catch (SQLException failure) {
      return 503;
    } finally {
      lock.unlock();
    }
  }

  // Build and probe outside the write lock. Once acquired, all previous borrowers have returned.
  private void replace(boolean recovering) throws Exception {
    long start = System.nanoTime();
    var credentials = vault.issue();
    var config = new HikariConfig();
    config.setJdbcUrl(
        "jdbc:postgresql://127.0.0.1:5432/postgres?sslmode=disable&connectTimeout=2&socketTimeout=2");
    config.setUsername(credentials.get("username"));
    config.setPassword(credentials.get("password"));
    config.setMinimumIdle(0);
    config.setMaximumPoolSize(4);
    config.setConnectionTimeout(600);
    long until = deadline(start, Long.parseLong(credentials.get("lease_duration")));
    var candidate = new HikariDataSource(config);
    try {
      query(candidate);
    } catch (Exception invalid) {
      candidate.close();
      throw invalid;
    }
    var old = pool;
    var previous = lease;
    var lock = gate.writeLock();
    lock.lock();
    try {
      pool = candidate;
      lease = credentials.get("lease_id");
      expiry = until;
    } finally {
      lock.unlock();
    }
    if (old != null) {
      old.close();
      if (!recovering) vault.revoke(previous);
    }
  }

  private void renew() throws Exception {
    long start = System.nanoTime();
    expiry = deadline(start, vault.renew(lease));
  }

  private synchronized void maintain() {
    if (stopped) return;
    try {
      long remaining = expiry - System.nanoTime();
      if (remaining <= 0) {
        replace(true);
        missed = false;
      } else if (remaining < TimeUnit.SECONDS.toNanos(6)) {
        renew();
      }
    } catch (Exception unavailable) {
      missed = true;
    }
  }

  private synchronized int command(String action) throws Exception {
    if (stopped) return 409;
    switch (action) {
      case "/password" -> {
        var wrong = vault.issue();
        pool.getHikariConfigMXBean().setPassword(wrong.get("password"));
        pool.getHikariPoolMXBean().softEvictConnections();
        vault.revoke(wrong.get("lease_id"));
      }
      case "/swap" -> replace(false);
      case "/renew" -> renew();
      case "/close" -> {
        var lock = gate.writeLock();
        lock.lock();
        try {
          stopped = true;
          pool.close();
          vault.revoke(lease);
        } finally {
          lock.unlock();
        }
      }
      default -> {
        return 404;
      }
    }
    return 200;
  }

  private void handle(HttpExchange exchange) throws java.io.IOException {
    try (exchange) {
      String action = exchange.getRequestURI().getPath();
      int code;
      try {
        if (exchange.getRequestMethod().equals("POST")) code = command(action);
        else
          code =
              switch (action) {
                case "/read" -> read(false);
                case "/hold" -> read(true);
                case "/release" -> {
                  release.countDown();
                  yield 200;
                }
                case "/busy" -> busy ? 200 : 409;
                case "/missed" -> missed ? 200 : 409;
                default -> 404;
              };
      } catch (Exception failed) {
        code = 500;
      }
      exchange.sendResponseHeaders(code, -1);
    }
  }

  /**
   * Starts the lab service without arguments. Startup failures return 1 without leaking exceptions.
   *
   * @param args no options are accepted
   */
  public static void main(String[] args) {
    try {
      if (args.length != 0) throw new IllegalArgumentException();
      var service = new Service();
      var server = HttpServer.create(new InetSocketAddress("127.0.0.1", 8080), 8);
      server.createContext("/", service::handle);
      server.setExecutor(Executors.newFixedThreadPool(4));
      server.start();
      Executors.newSingleThreadScheduledExecutor()
          .scheduleWithFixedDelay(service::maintain, 200, 200, TimeUnit.MILLISECONDS);
    } catch (Exception failure) {
      System.err.println("Service startup failed. Check Vault login and database readiness.");
      System.exit(1);
    }
  }
}

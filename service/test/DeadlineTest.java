package drill;

final class DeadlineTest {
  public static void main(String[] args) {
    long start = Long.MAX_VALUE - 3;
    if (Service.deadline(start, 9) - start != 9_000_000_000L) throw new AssertionError();
    for (long invalid : new long[] {-1, 0, 1, 121, Long.MAX_VALUE}) {
      try {
        Service.deadline(0, invalid);
        throw new AssertionError("invalid TTL accepted");
      } catch (IllegalArgumentException expected) {
        // Malformed TTLs must fail closed.
      }
    }
  }
}

const DEFAULT_POLL_MS = 60_000

export function screenPollIntervalMs(seconds: unknown): number {
  if (
    typeof seconds !== 'number' ||
    !Number.isFinite(seconds) ||
    seconds <= 0
  ) {
    return DEFAULT_POLL_MS
  }
  return Math.min(300, Math.max(15, seconds)) * 1000
}

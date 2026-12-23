/** A new random ID for a request that must take effect once however often it is sent. Not
 * crypto.randomUUID: a dashboard on http has none. */
export function onceId(): string {
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) =>
    b.toString(16).padStart(2, "0"),
  ).join("");
}

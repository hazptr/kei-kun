/** A new random ID for a dialog's requests: the server takes the same one once. Not
 * crypto.randomUUID: a dashboard on http has none. */
export function onceId(): string {
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) =>
    b.toString(16).padStart(2, "0"),
  ).join("");
}

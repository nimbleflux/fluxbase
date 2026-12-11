/**
 * The text the chatbot test dialog shows for a failed turn.
 *
 * The server attaches `detail`, the provider's own message, to an error
 * event for instance admins only. Without one the text is the error alone.
 */
export function formatChatError(error: string, detail?: string): string {
  const cause = detail?.trim()
  return cause ? `Error: ${error}\n\n${cause}` : `Error: ${error}`
}

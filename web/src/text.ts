// decodeText reads a file as the editor's text, or returns null for one that the
// editor would not write back as it was: bytes that are not UTF-8 (a world, an
// image, an old configuration in Latin-1) are lost in a string, and saving it
// ruined the file. A byte order mark is kept.
export function decodeText(bytes: ArrayBuffer): string | null {
  try {
    const text = new TextDecoder("utf-8", { fatal: true, ignoreBOM: true }).decode(bytes);
    return text.includes("\0") ? null : text;
  } catch {
    return null;
  }
}

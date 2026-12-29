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

// plainLineEndings gives a file's text as a text field holds it.
export const plainLineEndings = (text: string): string => text.replace(/\r\n?/g, "\n");

// keepLineEndings gives back to an edited text the line endings its file had: a
// text field turns them all into "\n", and a program may accept only the ones it
// writes. The lines before and after the change keep each their own, the changed
// ones take the most frequent.
export function keepLineEndings(onDisk: string, edited: string): string {
  if (!onDisk.includes("\r")) return edited;
  const parts = onDisk.split(/(\r\n|\r|\n)/);
  const had = parts.filter((_, i) => i % 2 === 0);
  const ends = parts.filter((_, i) => i % 2 === 1);
  const count = (end: string) => ends.filter((e) => e === end).length;
  const usual = ["\r\n", "\n", "\r"].reduce((a, b) => (count(b) > count(a) ? b : a));
  const now = edited.split("\n");
  const most = Math.min(had.length, now.length);
  let before = 0;
  while (before < most && had[before] === now[before]) before++;
  let after = 0;
  while (after < most - before && had[had.length - 1 - after] === now[now.length - 1 - after]) after++;
  const shift = had.length - now.length;
  return now
    .map((line, i) => {
      if (i === now.length - 1) return line;
      const end = i < before ? ends[i] : i >= now.length - after ? ends[i + shift] : usual;
      return line + (end ?? usual);
    })
    .join("");
}

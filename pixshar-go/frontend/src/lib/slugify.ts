const germanLetters: Record<string, string> = { ä: "ae", ö: "oe", ü: "ue", ß: "ss" };

/** Returns an empty string when the text has no letter or digit that a share link can hold. */
export function slugify(text: string): string {
  return (
    text
      // NFC joins a letter and its combining mark, so a decomposed "ü" also becomes "ue".
      .normalize("NFC")
      .toLowerCase()
      .replace(/[äöüß]/g, (letter) => germanLetters[letter])
      // NFKD splits the accents that remain off their letters, so "é" keeps its "e".
      .normalize("NFKD")
      .replace(/\p{M}+/gu, "")
      .replace(/[^a-z0-9]+/g, "-")
      .replace(/^-+|-+$/g, "")
  );
}

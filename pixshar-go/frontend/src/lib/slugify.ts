const germanLetters: Record<string, string> = { ä: "ae", ö: "oe", ü: "ue", ß: "ss" };

// Unicode gives these letters no decomposition, so normalizing cannot turn them into plain ones.
// The spellings are those of the Unicode CLDR Latin-ASCII transform.
const wholeLetters: Record<string, string> = {
  æ: "ae",
  œ: "oe",
  ø: "o",
  ł: "l",
  đ: "d",
  ð: "d",
  þ: "th",
  ħ: "h",
  ŋ: "n",
  ŧ: "t",
  ı: "i",
  ə: "e",
};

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
      .replace(/\p{L}/gu, (letter) => wholeLetters[letter] ?? letter)
      .replace(/[^a-z0-9]+/g, "-")
      .replace(/^-+|-+$/g, "")
  );
}

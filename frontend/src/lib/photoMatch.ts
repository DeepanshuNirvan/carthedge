/** What a photo can be matched to: one product of the sheet. */
export type PhotoTarget = { key: string; code: string; name: string; choices: string[] };

// what sellers add to a file name that says nothing about which product it is
const filler = new Set(['front', 'back', 'side', 'top', 'close', 'closeup', 'detail', 'copy', 'edited', 'edit', 'final', 'new', 'img', 'image', 'photo', 'pic']);

/** Words of a name, lower case. "KUR01pink" is two: a number ends a word when letters follow it. */
const words = (text: string) =>
  text
    .normalize('NFC')
    .toLowerCase()
    .replace(/(\p{N})(?=\p{L})/gu, '$1 ')
    .split(/[^\p{L}\p{M}\p{N}]+/u)
    .filter(Boolean);

/** How many leading words spell the label, however the two are spaced: KUR-01 is KUR01. 0 when they do not. */
function leading(file: string[], label: string) {
  const want = words(label).join('');
  let have = '';
  for (let i = 0; want && i < file.length && have.length < want.length; i++) {
    have += file[i];
    if (have === want) return i + 1;
  }
  return 0;
}

/** The colour a run of words names, the longest one when several do ("rani pink" over "pink"). */
function choiceIn(rest: string[], choices: string[]) {
  let best = { choice: '', size: 0, used: 0 };
  for (const choice of choices) {
    const size = words(choice).join('').length;
    for (let i = 0; i < rest.length && size > best.size; i++) {
      const used = leading(rest.slice(i), choice);
      if (used) best = { choice, size, used };
    }
  }
  return best;
}

/**
 * Finds the product a photo belongs to by its file name: it starts with the
 * item code (KUR01-pink-2.jpg) or the product name (Cotton Kurti blue.jpg).
 * Null when nothing fits or two products fit equally well: a photo on the
 * wrong product is worse than one the seller places by hand.
 */
export function matchPhoto(fileName: string, targets: PhotoTarget[]): { key: string; choice: string } | null {
  const file = words(fileName.replace(/\.[a-z0-9]{2,5}$/i, ''));
  let best: { key: string; choice: string; size: number } | null = null;
  let tie = false;
  for (const t of targets) {
    for (const label of [t.code, t.name]) {
      const used = leading(file, label);
      if (!used) continue;
      const rest = file.slice(used);
      const { choice, used: named } = choiceIn(rest, t.choices);
      // "kurti set red.jpg" is not a photo of "Kurti": after a name only a colour, a number or filler may follow
      if (label === t.name && rest.filter((w) => !/^\p{N}+$/u.test(w) && !filler.has(w)).length > named) continue;
      const size = words(label).join('').length;
      if (best && best.key !== t.key && size === best.size) tie = true;
      if (!best || size > best.size) {
        best = { key: t.key, choice, size };
        tie = false;
      }
    }
  }
  return best && !tie ? { key: best.key, choice: best.choice } : null;
}

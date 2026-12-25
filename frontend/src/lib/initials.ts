/**
 * Up to two letters that stand in for a missing logo or photo. Whole
 * characters only, and real words before symbols: "🌸 Bloom & Co" is BC.
 */
export const initials = (name: string) => {
  const words = name.trim().split(/\s+/);
  const lettered = words.filter((w) => /^[\p{L}\p{N}]/u.test(w));
  return (lettered.length ? lettered : words)
    .slice(0, 2)
    .map((w) => [...w][0] ?? '')
    .join('')
    .toUpperCase();
};

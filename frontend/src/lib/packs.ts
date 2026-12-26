/** "12 months" or "90 days": how long a bought pack stays usable. */
export const packValidity = (days: number) => (days >= 365 ? '12 months' : `${days} days`);

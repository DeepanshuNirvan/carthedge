/**
 * A plan picked on the pricing page ("Buy Growth now"), carried through
 * sign-up or log-in as `?plan=` and handed to Billing as `?buy=`, which asks
 * to pay for it. The code is only a hint: Billing checks it against the plans.
 */
export const buyPlanFromUrl = (): string => {
  const plan = new URLSearchParams(window.location.search).get('plan') ?? '';
  return /^[a-z0-9-]{1,40}$/.test(plan) ? plan : '';
};

/** Where a seller lands once signed in: Billing for a plan they chose, else the dashboard. */
export const afterSignIn = (plan: string) => (plan ? `/app/billing?buy=${plan}` : '/app');

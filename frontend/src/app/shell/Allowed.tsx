import type { ReactNode } from 'react';
import { KeyRound } from 'lucide-react';
import { useAccess } from '@/api/team';
import type { Perm } from '@/api/types';
import { mayOpen } from './nav';
import { EmptyState } from '@/ui/EmptyState';

/** A page for logins with any one of `need` ('admin' = the owner and admins), or who to ask for it. */
export function Allowed({ need, children }: { need: Perm[] | 'admin'; children: ReactNode }) {
  if (mayOpen(useAccess(), need)) return <>{children}</>;
  return (
    <EmptyState
      titleAs="h1"
      icon={<KeyRound className="size-6" aria-hidden />}
      title="Your login does not open this page"
      message="Ask the shop owner to switch it on for you. It opens here as soon as they do."
    />
  );
}

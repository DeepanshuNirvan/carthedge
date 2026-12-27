import { useEffect, useRef, useState } from 'react';
import { AnimatePresence, motion } from 'framer-motion';
import { Link, useSearchParams } from 'react-router-dom';
import { Bot, Check, Inbox as InboxIcon, Lock, MessageSquareText, Pause, Play, ScanText, Send, Target, Trash2, Wand2 } from 'lucide-react';
import type { AiDraft, ChatCart, ConversationMessage, ConversationSummary, DraftData, DraftItem } from '@/api/types';
import { useAiMutations, useDrafts } from '@/api/ai';
import { useChannels, useConversation, useConversations, useChannelMutations } from '@/api/messaging';
import { useCan } from '@/api/plans';
import { useAccess } from '@/api/team';
import { useProduct } from '@/api/products';
import { isConflict } from '@/api/http';
import { useAuth } from '@/store/auth';
import { toast } from '@/store/ui';
import { useCopy } from '@/hooks/useCopy';
import { timeAgo } from '@/lib/date';
import { initials } from '@/lib/initials';
import { cn } from '@/lib/cn';
import { hiddenPhone } from '@/lib/validators';
import { paiseToRupees, rupeesToPaise } from '@/lib/money';
import { PageHeader } from '../shell/PageHeader';
import { Card, CardHeader } from '@/ui/Card';
import { Button } from '@/ui/Button';
import { buttonLink } from '@/ui/buttonLink';
import { Field, Input, Select, Textarea } from '@/ui/Input';
import { Badge } from '@/ui/Badge';
import { MoneyText } from '@/ui/MoneyText';
import { SkeletonRows } from '@/ui/Skeleton';
import { EmptyState } from '@/ui/EmptyState';
import { Modal } from '@/ui/Modal';
import { LoadMore } from '@/ui/LoadMore';

const sourceBadge = (source?: string) =>
  source === 'whatsapp'
    ? { label: 'WhatsApp', tone: 'jade' as const }
    : source === 'instagram'
      ? { label: 'Instagram', tone: 'gold' as const }
      : null;

// what the seller needs to know about a chat at a glance, most urgent first
const chatState = (c: Pick<ConversationSummary, 'stage' | 'draftId' | 'aiPaused'>) =>
  c.stage === 'handoff'
    ? { label: 'Needs you', tone: 'danger' as const }
    : c.draftId
      ? { label: 'Confirm order', tone: 'gold' as const }
      : c.stage === 'confirming'
        ? { label: 'Awaiting buyer', tone: 'neutral' as const }
        : c.aiPaused
          ? { label: 'AI paused', tone: 'neutral' as const }
          : null;

/** Who wrote a message from the shop's side; a reply with no name came from outside CartHedge or before team logins. */
const authorOf = (m: ConversationMessage | undefined, me: string | undefined, owner: boolean) =>
  m?.author === 'ai'
    ? 'AI'
    : m?.author === 'system'
      ? 'Order update'
      : m?.author === 'seller'
        ? m.sentBy
          ? m.sentBy === me
            ? 'You'
            : m.sentBy
          : owner
            ? 'You'
            : 'Shop'
        : '';

function cartLine(cart: ChatCart | undefined) {
  const items = cart?.items ?? [];
  if (items.length === 0) return '';
  const parts = [items.map((i) => `${i.qty}× ${i.name}${i.variant ? ` (${i.variant})` : ''}`).join(', ')];
  if (cart?.name) parts.push(cart.name);
  if (cart?.address.pincode) parts.push(cart.address.pincode);
  if (cart?.payment) parts.push(cart.payment.toUpperCase());
  return parts.join(' · ');
}

/** a buyer wrote moments ago and the assistant is on: it is composing the answer */
const replyingNow = (c: ConversationSummary) =>
  !c.aiPaused && c.stage !== 'handoff' && c.unread > 0 && Date.now() - new Date(c.lastMessageAt).getTime() < 90_000;

function Inbox({ onOpen }: { onOpen: (id: string) => void }) {
  const chats = useConversations();
  const { data: convos, isLoading } = chats;
  const { data: channels } = useChannels();
  const connected = channels.some((c) => c.status === 'connected');
  const { admin } = useAccess();
  return (
    <Card>
      <CardHeader title="Inbox" subtitle="Chats from your Instagram and WhatsApp, saved here automatically" />
      <div className="p-5 pt-4">
        {isLoading ? (
          <SkeletonRows rows={3} />
        ) : convos && convos.length > 0 ? (
          <ul className="-mx-2 divide-y">
            {convos.map((c) => {
              const b = sourceBadge(c.channel);
              const state = chatState(c);
              return (
                <li key={c.id}>
                  <button
                    className="flex w-full items-center gap-3 rounded-lg px-2 py-3 text-left transition-colors hover:bg-[rgb(var(--field)/0.05)]"
                    onClick={() => onOpen(c.id)}
                  >
                    <span className="relative flex size-11 shrink-0 items-center justify-center rounded-full bg-[rgb(var(--field)/0.08)] text-sm font-semibold text-mid">
                      {initials(c.contactName || c.contactId) || '?'}
                      {c.unread > 0 && (
                        <span className="absolute -right-0.5 -top-0.5 flex min-w-[18px] items-center justify-center rounded-full bg-jade-500 px-1 text-[10px] font-bold text-[rgb(var(--text-on-accent))] ring-2 ring-[rgb(var(--surface))]">
                          {c.unread}
                        </span>
                      )}
                    </span>
                    <span className="min-w-0 flex-1">
                      <span className="flex items-baseline justify-between gap-2">
                        <span className={cn('truncate text-sm text-hi', c.unread > 0 ? 'font-semibold' : 'font-medium')}>
                          {c.contactName || c.contactId}
                        </span>
                        <span className="shrink-0 text-[11.5px] text-low">{timeAgo(c.lastMessageAt)}</span>
                      </span>
                      {replyingNow(c) ? (
                        <span className="mt-1 flex items-center gap-1.5 text-xs font-medium text-jade-ink">
                          <span className="flex items-center gap-0.5" aria-hidden>
                            <span className="typing-dot !size-[5px]" />
                            <span className="typing-dot !size-[5px]" />
                            <span className="typing-dot !size-[5px]" />
                          </span>
                          Assistant replying
                        </span>
                      ) : (
                        <span className="mt-0.5 block truncate text-xs text-low">{c.preview}</span>
                      )}
                      <span className="mt-1.5 flex flex-wrap items-center gap-1.5">
                        {b && <Badge tone={b.tone}>{b.label}</Badge>}
                        {state && <Badge tone={state.tone}>{state.label}</Badge>}
                        {c.lastOrderCode && (
                          <Badge tone="jade">
                            {c.lastOrderCode}, {c.lastOrderStatus}
                          </Badge>
                        )}
                      </span>
                    </span>
                  </button>
                </li>
              );
            })}
          </ul>
        ) : (
          <EmptyState
            icon={<InboxIcon className="size-5" />}
            title="No conversations yet"
            message={
              connected
                ? 'You are connected. When a buyer writes to you, the chat shows up here.'
                : `${admin ? 'Connect' : 'Ask the owner to connect'} Instagram or WhatsApp. Buyer chats then appear here, and their orders as drafts.`
            }
            action={
              !connected &&
              admin && (
                <Link to="/app/settings" className={buttonLink('secondary')}>
                  Connect a channel
                </Link>
              )
            }
          />
        )}
        <LoadMore list={chats} noun="chats" />
      </div>
    </Card>
  );
}

/** The chat as the buyer sees it, newest at the bottom. When the last word is the
 *  buyer's and the assistant is on, it shows the assistant composing: replies land
 *  within seconds of the buyer going quiet. */
function Thread({ messages, replying }: { messages: ConversationMessage[]; replying: boolean }) {
  const end = useRef<HTMLDivElement>(null);
  const me = useAuth((s) => s.person?.name);
  const { owner } = useAccess();
  const last = messages[messages.length - 1];
  const composing =
    replying && last?.direction === 'in' && Date.now() - new Date(last.createdAt).getTime() < 90_000;
  useEffect(() => {
    end.current?.scrollIntoView({ block: 'end' });
  }, [messages.length, composing]);

  return (
    <div className="flex max-h-[22rem] flex-col gap-1.5 overflow-y-auto overscroll-contain rounded-lg bg-[rgb(var(--field)/0.04)] p-3 hairline">
      {messages.map((m, i) => {
        const prev = messages[i - 1];
        const author = m.direction === 'out' ? authorOf(m, me, owner) : '';
        const showAuthor = author && (prev?.direction !== 'out' || authorOf(prev, me, owner) !== author);
        return (
          <div key={i} className={cn('flex max-w-[85%] flex-col gap-0.5', m.direction === 'in' ? '' : 'ml-auto items-end')}>
            {showAuthor && <span className="px-1 pt-1.5 text-[11px] font-medium text-low">{author}</span>}
            <div
              className={cn(
                'whitespace-pre-wrap rounded-[18px] px-3.5 py-2 text-sm text-hi',
                m.direction === 'in'
                  ? 'rounded-bl-md bg-[rgb(var(--field)/0.09)]'
                  : m.author === 'seller'
                    ? 'rounded-br-md bg-info/14'
                    : 'rounded-br-md bg-jade-500/16',
              )}
            >
              {m.body}
            </div>
          </div>
        );
      })}
      <AnimatePresence>
        {composing && (
          <motion.div
            initial={{ opacity: 0, y: 6, scale: 0.95 }}
            animate={{ opacity: 1, y: 0, scale: 1 }}
            exit={{ opacity: 0 }}
            className="ml-auto flex items-center gap-2"
            aria-live="polite"
          >
            <span className="text-[11px] text-low">Assistant is replying</span>
            <span className="flex items-center gap-1 rounded-[18px] rounded-br-md bg-jade-500/16 px-3.5 py-3 text-jade-ink">
              <span className="typing-dot" />
              <span className="typing-dot" />
              <span className="typing-dot" />
            </span>
          </motion.div>
        )}
      </AnimatePresence>
      <div ref={end} />
    </div>
  );
}

function ConversationModal({
  id,
  drafts,
  onReview,
  onClose,
}: {
  id: string;
  drafts: AiDraft[];
  onReview: (d: AiDraft) => void;
  onClose: () => void;
}) {
  const { data: conv, isLoading, isError } = useConversation(id);
  const { reply, setAi } = useChannelMutations();
  const [text, setText] = useState('');
  const draft = conv?.draftId ? drafts.find((d) => d.id === conv.draftId && d.status === 'pending') : undefined;
  const building = cartLine(conv?.cart);

  return (
    <Modal open onClose={onClose} title={conv ? conv.contactName || conv.contactId : 'Conversation'} wide>
      {isError ? (
        // a link to a chat that was erased or belongs elsewhere
        <p className="text-sm text-mid">This chat is no longer available.</p>
      ) : isLoading || !conv ? (
        <SkeletonRows rows={4} />
      ) : (
        <>
          <div className="mb-3 flex flex-wrap items-center gap-2">
            {chatState(conv) && <Badge tone={chatState(conv)!.tone}>{chatState(conv)!.label}</Badge>}
            <span className="text-xs text-low">
              {conv.aiPaused ? 'Assistant paused on this chat' : 'Assistant replying on this chat'}
            </span>
            <Button
              size="sm"
              variant="ghost"
              className="ml-auto"
              icon={conv.aiPaused ? <Play className="size-4" /> : <Pause className="size-4" />}
              loading={setAi.isPending}
              onClick={() =>
                setAi.mutate(
                  { id, paused: !conv.aiPaused },
                  {
                    onSuccess: () => toast('success', conv.aiPaused ? 'Assistant resumed' : 'Assistant paused'),
                    onError: (e) => toast('error', 'Could not update', e.message),
                  },
                )
              }
            >
              {conv.aiPaused ? 'Resume AI' : 'Pause AI'}
            </Button>
          </div>
          {conv.stage === 'handoff' && (
            <p className="mb-3 rounded-md border border-danger/30 bg-danger/10 p-3 text-sm text-hi">
              The assistant stepped back because this buyer needs you. Reply below, then resume the assistant when you are done.
            </p>
          )}
          <Thread messages={conv.messages} replying={!conv.aiPaused && conv.stage !== 'handoff'} />
          {building && !draft && (
            <p className="mt-3 text-xs text-low">
              Order being built: <span className="text-mid">{building}</span>
            </p>
          )}
          {draft && (
            <div className="mt-4 flex flex-wrap items-center justify-between gap-3 rounded-md border border-jade-500/30 bg-jade-500/10 p-3">
              <p className="text-sm text-hi">The assistant drafted an order from this chat. Check it before it is placed.</p>
              <Button size="sm" onClick={() => onReview(draft)}>
                Review &amp; confirm
              </Button>
            </div>
          )}
          <form
            className="mt-4 flex gap-2"
            onSubmit={(e) => {
              e.preventDefault();
              if (!text.trim() || reply.isPending) return;
              reply.mutate(
                { id, text, seen: conv.messages[conv.messages.length - 1]?.id },
                {
                  onSuccess: () => setText(''),
                  // a colleague answered first: their reply loads above, and what was typed stays
                  onError: (err) => toast(isConflict(err) ? 'info' : 'error', isConflict(err) ? 'Not sent yet' : 'Reply failed', err.message),
                },
              );
            }}
          >
            <Input
              aria-label="Your reply"
              placeholder={`Reply on ${sourceBadge(conv.channel)?.label ?? conv.channel}…`}
              value={text}
              onChange={(e) => setText(e.target.value)}
            />
            <Button type="submit" icon={<Send className="size-4" />} loading={reply.isPending} disabled={!text.trim()}>
              Send
            </Button>
          </form>
        </>
      )}
    </Modal>
  );
}

/** The size or option of a draft line. The chat often leaves it out, and an order needs one. */
function LineOption({ item, onPick }: { item: DraftItem; onPick: (variant: string, price: number) => void }) {
  const { data: product } = useProduct(item.productId || undefined);
  if (!product || product.variants.length === 0) return item.variant ? <span className="text-low">{item.variant}</span> : null;
  return (
    <Select
      aria-label={`Option for ${item.name}`}
      className="h-9 text-xs"
      value={product.variants.some((v) => v.name === item.variant) ? item.variant : ''}
      onChange={(e) => {
        const v = product.variants.find((x) => x.name === e.target.value);
        if (v) onPick(v.name, v.price || product.price);
      }}
    >
      <option value="">{item.variant || 'Choose an option'}</option>
      {product.variants.map((v) => (
        <option key={v.id} value={v.name} disabled={!v.inStock}>
          {v.name}
          {v.inStock ? '' : ' (sold out)'}
        </option>
      ))}
    </Select>
  );
}

function DraftReview({ draft, onClose }: { draft: AiDraft | null; onClose: () => void }) {
  const { confirm, discard } = useAiMutations();
  const [edited, setEdited] = useState<DraftData | null>(null);
  const data = edited ?? draft?.draft ?? null;

  if (!draft || !data) return <Modal open={false} onClose={onClose} title="Draft" children={null} />;

  const setField = (patch: Partial<DraftData>) => setEdited({ ...data, ...patch });
  const setItem = (i: number, patch: Partial<DraftItem>) =>
    setField({ items: data.items.map((it, j) => (j === i ? { ...it, ...patch } : it)) });
  const setAddress = (patch: Partial<DraftData['address']>) =>
    setEdited({ ...data, address: { ...data.address, ...patch } });

  return (
    <Modal open onClose={onClose} title="Review draft order" wide>
      <div className="mb-4 flex items-center gap-2">
        <Badge tone={draft.confidence >= 80 ? 'jade' : 'gold'}>
          <Target className="size-3" /> {draft.confidence}% confident
        </Badge>
        <span className="text-xs text-low">{timeAgo(draft.createdAt)}</span>
      </div>

      <div className="grid gap-4 sm:grid-cols-2">
        <Field label="Buyer name">
          <Input value={data.customerName} onChange={(e) => setField({ customerName: e.target.value })} />
        </Field>
        <Field label="Phone" hint={hiddenPhone(data.phone) ? 'Hidden on your login. The order still gets the full number.' : undefined}>
          <Input value={data.phone} readOnly={hiddenPhone(data.phone)} onChange={(e) => setField({ phone: e.target.value })} />
        </Field>
        <div className="sm:col-span-2">
          <Field label="Address">
            <Input value={data.address.line} onChange={(e) => setAddress({ line: e.target.value })} />
          </Field>
        </div>
        <div className="grid grid-cols-2 gap-3 sm:col-span-2 sm:grid-cols-3">
          <Field label="City">
            <Input value={data.address.city} onChange={(e) => setAddress({ city: e.target.value })} />
          </Field>
          <Field label="State">
            <Input value={data.address.state} onChange={(e) => setAddress({ state: e.target.value })} />
          </Field>
          <div className="col-span-2 sm:col-span-1">
            <Field label="Pincode">
              <Input value={data.address.pincode} onChange={(e) => setAddress({ pincode: e.target.value })} />
            </Field>
          </div>
        </div>
      </div>

      <h3 className="mb-2 mt-5 text-[13px] font-semibold text-mid">Items</h3>
      <ul className="divide-y rounded-lg bg-[rgb(var(--field)/0.04)] px-4 hairline">
        {data.items.map((item, i) => (
          <li key={i} className="flex flex-wrap items-center justify-between gap-x-3 gap-y-2 py-2.5 text-sm">
            <span className="text-hi">
              {item.qty}× {item.name}
              {item.productId ? (
                <Badge tone="jade" className="ml-2">Matched</Badge>
              ) : (
                <Badge tone="gold" className="ml-2">Custom</Badge>
              )}
            </span>
            <span className="ml-auto flex items-center gap-3">
              <LineOption item={item} onPick={(variant, price) => setItem(i, { variant, price })} />
              {!item.productId && (
                // not in the catalog, so only the seller knows what it costs
                <span className="w-24">
                  <Input
                    aria-label={`Price of one ${item.name} in rupees`}
                    inputMode="decimal"
                    placeholder="₹ each"
                    defaultValue={item.price ? paiseToRupees(item.price) : ''}
                    onChange={(e) => setItem(i, { price: rupeesToPaise(e.target.value) ?? 0 })}
                  />
                </span>
              )}
              <MoneyText paise={item.price * item.qty} />
            </span>
          </li>
        ))}
      </ul>
      <p className="mt-2 text-xs text-low">
        Payment: <span className="uppercase text-mid">{data.paymentMethod || 'cod'}</span>
        {data.notes && <> · {data.notes}</>}
      </p>

      <div className="mt-6 flex gap-3">
        <Button
          icon={<Check className="size-4" />}
          loading={confirm.isPending}
          onClick={() =>
            confirm.mutate(
              { id: draft.id, overrides: edited ?? undefined },
              {
                onSuccess: () => {
                  toast('success', 'Order created', 'It is now on your board as new.');
                  onClose();
                },
                onError: (e) => toast('error', 'Could not confirm', e.message),
              },
            )
          }
        >
          Confirm order
        </Button>
        <Button
          variant="ghost"
          icon={<Trash2 className="size-4" />}
          loading={discard.isPending}
          onClick={() =>
            discard.mutate(draft.id, {
              onSuccess: () => {
                toast('info', 'Draft discarded');
                onClose();
              },
              onError: (e) => toast('error', 'Could not discard', e.message),
            })
          }
        >
          Discard
        </Button>
      </div>
    </Modal>
  );
}

export default function AiDeskPage() {
  const [conversation, setConversation] = useState('');
  const [question, setQuestion] = useState('');
  const [reply, setReply] = useState('');
  const [reviewing, setReviewing] = useState<AiDraft | null>(null);
  const [openConvId, setOpenConvId] = useState<string | null>(null);
  // alerts and enquiries link here with ?conversation=<id>: open that chat
  const [params, setParams] = useSearchParams();
  const linked = params.get('conversation');
  useEffect(() => {
    if (linked) setOpenConvId(linked);
  }, [linked]);
  // closing drops the link too, so a reload or back does not reopen the chat
  const closeConv = () => {
    setOpenConvId(null);
    if (linked) setParams({}, { replace: true });
  };
  const { data: drafts, isLoading } = useDrafts();
  const { parse, reply: replyMut } = useAiMutations();
  const canReply = useCan('aiReply').allowed;
  const { admin } = useAccess();
  const { copied, copy } = useCopy();

  const doParse = () => {
    if (conversation.trim().length < 10) {
      toast('error', 'Paste the whole thread', 'A few lines of chat give the AI enough to work with.');
      return;
    }
    parse.mutate(conversation, {
      onSuccess: (draft) => {
        setConversation('');
        setReviewing(draft);
      },
      onError: (e) => toast('error', 'Could not parse', e.message),
    });
  };

  const pending = (drafts ?? []).filter((d) => d.status === 'pending');
  const draftsCard = (
    <Card>
      <CardHeader title="Pending drafts" subtitle="Orders read from chats, waiting for you to confirm with one tap" />
      <div className="p-5 pt-4">
        {isLoading ? (
          <SkeletonRows rows={3} />
        ) : pending.length > 0 ? (
          <ul className="divide-y">
            {pending.map((d) => (
              <li key={d.id} className="flex flex-wrap items-center gap-x-3 gap-y-2 py-3.5">
                {/* lit only where the seller is needed (unsure, or nothing matched). The draft is the AI's reading, so it is set in hairline
                    (dotted) type until confirmed; how sure it is reads as words, not a score pill. */}
                <span className="bulb size-2 shrink-0" data-lit={d.confidence < 80 || d.draft.items.length === 0} />
                <div className="min-w-0 flex-1 basis-[80%] sm:basis-0">
                  <p className="truncate text-sm text-hi">
                    <span className="font-medium">{d.draft.customerName || 'Unknown buyer'}</span>
                    <span className="text-low">, </span>
                    <span className="text-mid underline decoration-dotted decoration-[rgb(var(--text-low)/0.6)] underline-offset-[3px]">
                      {d.draft.items.map((i) => `${i.qty}x ${i.name}`).join(', ') || 'no items matched'}
                    </span>
                  </p>
                  <p className="mt-0.5 truncate text-xs text-low">{d.conversation.slice(0, 90)}…</p>
                </div>
                {sourceBadge(d.source) && <Badge tone={sourceBadge(d.source)!.tone}>{sourceBadge(d.source)!.label}</Badge>}
                <span className={cn('text-xs font-medium', d.confidence >= 80 ? 'text-jade-ink' : 'text-gold-ink')}>
                  {d.confidence >= 80 ? 'AI is sure' : d.confidence >= 50 ? 'Check details' : 'Needs a closer look'}
                </span>
                <span className="hidden text-xs text-low sm:inline">{timeAgo(d.createdAt)}</span>
                <Button size="sm" variant="secondary" className="ml-auto" onClick={() => setReviewing(d)}>
                  Review
                </Button>
              </li>
            ))}
          </ul>
        ) : (
          <EmptyState
            icon={<Bot className="size-5" />}
            title="No drafts waiting"
            message="Orders read from chats wait here until you confirm or remove them."
          />
        )}
      </div>
    </Card>
  );

  return (
    <>
      <PageHeader title="AI order desk" subtitle="Chats the assistant is handling, and orders waiting for your tap" />

      {/* the live side leads: chats the assistant is handling and drafts waiting for a tap.
          The manual tools (paste a chat, draft a reply) sit beside them on wide screens, below on phones. */}
      <div className="grid items-start gap-4 xl:grid-cols-[minmax(0,1.45fr)_minmax(0,1fr)]">
        <div className="flex min-w-0 flex-col gap-4">
          {/* orders waiting for a tap come before the chats */}
          {pending.length > 0 && draftsCard}
          <Inbox onOpen={setOpenConvId} />
          {pending.length === 0 && draftsCard}
        </div>
        <div className="flex min-w-0 flex-col gap-4">
          <Card glass className="relative overflow-hidden">
            <div
              aria-hidden
              className="absolute inset-x-0 top-0 h-px bg-gradient-to-r from-transparent via-jade-400 to-transparent"
            />
            <CardHeader
              title="Turn a chat into an order"
              subtitle="Paste any chat, Hinglish too. It finds the item, address and payment."
              action={
                <span className="grid size-9 place-items-center rounded-full bg-jade-500/15 text-jade-ink">
                  <ScanText className="size-4.5" />
                </span>
              }
            />
            <div className="relative flex flex-col gap-4 p-5 pt-4">
              <Textarea
                rows={7}
                placeholder={"Paste the buyer's messages here. Example:\nye wala 2 piece chahiye, COD karwa do\nFlat 4, MG Road, Pune 411001\nRahul 98xxxxxxx0"}
                value={conversation}
                onChange={(e) => setConversation(e.target.value)}
                aria-label="DM conversation"
              />
              <Button icon={<Wand2 className="size-4" />} loading={parse.isPending} onClick={doParse}>
                {parse.isPending ? 'Reading the chat…' : 'Draft the order'}
              </Button>
            </div>
          </Card>

          <Card>
            <CardHeader title="Reply assistant" subtitle="Get a ready reply to a buyer's question, in your tone" />
            <div className="flex flex-col gap-4 p-5 pt-4">
              <Field label="Buyer's question">
                <Input
                  placeholder="Like: price kya hai?"
                  value={question}
                  onChange={(e) => setQuestion(e.target.value)}
                  disabled={!canReply}
                />
              </Field>
              {canReply ? (
                <Button
                  variant="secondary"
                  icon={<MessageSquareText className="size-4" />}
                  loading={replyMut.isPending}
                  onClick={() =>
                    replyMut.mutate(question, {
                      onSuccess: (r) => setReply(r.reply),
                      onError: (e) => toast('error', 'No reply generated', e.message),
                    })
                  }
                >
                  Suggest reply
                </Button>
              ) : (
                <p className="flex flex-wrap items-center gap-2 text-xs text-low">
                  <Lock className="size-3.5" /> The reply assistant needs a higher plan.
                  {admin && (
                    <Link to="/app/billing" className="font-medium text-jade-ink hover:underline">
                      See plans
                    </Link>
                  )}
                </p>
              )}
              {reply && (
                <div className="rounded-lg bg-[rgb(var(--field)/0.04)] p-4 hairline">
                  <p className="whitespace-pre-wrap text-sm leading-relaxed text-hi">{reply}</p>
                  <Button variant="ghost" size="sm" className="mt-2" onClick={() => copy(reply)}>
                    {copied ? 'Copied' : 'Copy reply'}
                  </Button>
                </div>
              )}
            </div>
          </Card>
        </div>
      </div>

      {openConvId && (
        <ConversationModal
          id={openConvId}
          drafts={drafts ?? []}
          onReview={(d) => {
            closeConv();
            setReviewing(d);
          }}
          onClose={closeConv}
        />
      )}
      {reviewing && <DraftReview draft={reviewing} onClose={() => setReviewing(null)} />}
    </>
  );
}

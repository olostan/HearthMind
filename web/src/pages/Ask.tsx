import { useState, type FormEvent } from 'react';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { api } from '../api/client';
import type { Answer, ChatSession, ChatTurn, List } from '../api/types';
import { CoverageNote, Statements } from '../components/domain';
import { ActionStatus, Card, ConfirmButton, errorText, Loaded, Page, useAction } from '../components/ui';
import { useI18n, type Key } from '../i18n';
import { useCorrection, type CorrectionBody } from './Clip';

const INTENTS = ['last_seen', 'presence', 'events', 'count', 'supplies', 'routine', 'coverage', 'search', 'sounds', 'changes', 'explain', 'correction', 'unsupported'];

function ProposalCard({ p }: { p: NonNullable<Answer['proposal']> }) {
  const { t } = useI18n();
  const correct = useCorrection();
  const [discarded, setDiscarded] = useState(false);
  if (discarded) return null;
  return <div className="proposal">
    <h3>{t('ask.proposal')}</h3>
    <p>{p.description}</p>
    {!correct.isSuccess && <div className="row">
      <button type="button" className="primary" disabled={correct.isPending}
        onClick={() => correct.mutate({ type: p.type as CorrectionBody['type'], track_id: p.track_id, entity_id: p.entity_id })}>
        {t('ask.proposal.confirm')}
      </button>
      <button type="button" onClick={() => setDiscarded(true)}>{t('ask.proposal.dismiss')}</button>
    </div>}
    <ActionStatus m={correct} ok={t('ask.proposal.saved')} />
  </div>;
}

interface Turn { q: string; a: Answer; at?: string }

function TurnCard({ turn: { q, a, at } }: { turn: Turn }) {
  const { t, dateTime } = useI18n();
  return <Card>
    <p className="muted">{t('ask.you')}{at && ` · ${dateTime(at)}`}</p>
    <p><strong>{q}</strong></p>
    <div lang={a.language}>
      {a.unsupported && <p className="notice warn">{t('ask.unsupported', { reason: a.unsupported })}</p>}
      {a.statements.length > 0 ? <Statements items={a.statements} /> : !a.unsupported && <p>{t('ask.noStatements')}</p>}
    </div>
    {a.coverage && <CoverageNote c={a.coverage} />}
    {/* A stored answer is history: it is never acted on again. */}
    {a.proposal && (at ? <p className="muted">{t('ask.proposal.past', { text: a.proposal.description })}</p> : <ProposalCard p={a.proposal} />)}
    <p className="muted">
      {INTENTS.includes(a.intent) && <>{t('ask.intent', { intent: t(`intent.${a.intent}` as Key) })} · </>}
      {t(`ask.mode.${a.mode}`)}
    </p>
  </Card>;
}

function History({ current, onOpen, onDeleted }: {
  current: string | null; onOpen: (id: string) => void; onDeleted: (id: string) => void;
}) {
  const { t, dateTime } = useI18n();
  const q = useQuery({ queryKey: ['chat-sessions'], queryFn: () => api<List<ChatSession>>('/chat/sessions') });
  const remove = useAction((id: string) => api(`/chat/sessions/${id}`, { method: 'DELETE' }).then(() => onDeleted(id)), ['chat-sessions']);
  return <details className="card">
    <summary>{t('chat.history')}</summary>
    <p className="muted">{t('chat.history.help')}</p>
    <Loaded q={q}>{(l) => l.items.length === 0 ? <p>{t('chat.empty')}</p> : <ul className="plain">
      {l.items.map((s) => <li key={s.id} className="item">
        <span className="block"><strong>{s.title}</strong> <span className="muted">{dateTime(s.created_at)}</span></span>
        <span className="row">
          <button type="button" aria-current={current === s.id || undefined} aria-label={t('chat.openNamed', { title: s.title })} onClick={() => onOpen(s.id)}>{t('chat.open')}</button>
          <ConfirmButton danger label={t('chat.delete')} message={t('chat.delete.confirm', { title: s.title })} onConfirm={() => remove.mutate(s.id)} />
        </span>
      </li>)}
    </ul>}</Loaded>
    <ActionStatus m={remove} />
  </details>;
}

export function Ask() {
  const { t, lang } = useI18n();
  const qc = useQueryClient();
  // Held in memory only; chat history is not stored on the device.
  const [chat, setChat] = useState<{ id: string | null; turns: Turn[] }>({ id: null, turns: [] });
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const reset = () => { setChat({ id: null, turns: [] }); setError(null); };
  async function open(id: string) {
    setBusy(true); setError(null);
    try {
      const l = await api<List<ChatTurn>>(`/chat/sessions/${id}`);
      setChat({ id, turns: l.items.map((x) => ({ q: x.question, a: x.answer, at: x.at })) });
    } catch (err) { setError(err); }
    setBusy(false);
  }
  async function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const form = e.currentTarget;
    const question = String(new FormData(form).get('question')).trim();
    if (!question) return;
    setBusy(true); setError(null);
    try {
      const a = await api<Answer>('/ask', { method: 'POST', body: { question, language: lang, ...(chat.id ? { session_id: chat.id } : {}) } });
      // The server starts a new session if ours no longer exists.
      setChat((c) => ({ id: a.session_id, turns: [...c.turns, { q: question, a }] }));
      form.reset();
      void qc.invalidateQueries({ queryKey: ['chat-sessions'] });
    } catch (err) { setError(err); }
    setBusy(false);
  }
  return <Page title={t('nav.ask')} actions={<button type="button" disabled={busy || chat.turns.length === 0} onClick={reset}>{t('chat.new')}</button>}>
    <History current={chat.id} onOpen={open} onDeleted={(id) => { if (id === chat.id) reset(); }} />
    <div className="turns" aria-live="polite">
      {chat.turns.map((turn, i) => <TurnCard key={`${chat.id}:${i}`} turn={turn} />)}
    </div>
    {busy && <p role="status">{t('ask.thinking')}</p>}
    {error !== null && <p role="alert" className="notice warn">{t('common.actionFailed', { message: errorText(error, t) })}</p>}
    <form className="row end ask" onSubmit={submit}>
      <label className="field grow"><span>{t('ask.question')}</span><input name="question" placeholder={t('ask.hint')} autoComplete="off" maxLength={1000} required /></label>
      <button type="submit" className="primary" disabled={busy}>{t('ask.send')}</button>
    </form>
  </Page>;
}

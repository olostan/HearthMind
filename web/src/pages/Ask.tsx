import { useState, type FormEvent } from 'react';
import { api } from '../api/client';
import type { Answer } from '../api/types';
import { CoverageNote, Statements } from '../components/domain';
import { ActionStatus, Card, errorText, Page } from '../components/ui';
import { useI18n } from '../i18n';
import { useCorrection, type CorrectionBody } from './Clip';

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

export function Ask() {
  const { t, lang } = useI18n();
  // Held in memory only; chat history is not stored on the device.
  const [turns, setTurns] = useState<{ q: string; a: Answer }[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  async function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const form = e.currentTarget;
    const question = String(new FormData(form).get('question')).trim();
    if (!question) return;
    setBusy(true); setError(null);
    try {
      const session_id = turns.at(-1)?.a.session_id;
      const a = await api<Answer>('/ask', { method: 'POST', body: { question, language: lang, ...(session_id ? { session_id } : {}) } });
      setTurns((x) => [...x, { q: question, a }]);
      form.reset();
    } catch (err) { setError(err); }
    setBusy(false);
  }
  return <Page title={t('nav.ask')}>
    <div className="turns" aria-live="polite">
      {turns.map(({ q, a }, i) => <Card key={i}>
        <p className="muted">{t('ask.you')}</p>
        <p><strong>{q}</strong></p>
        <div lang={a.language}>
          {a.unsupported && <p className="notice warn">{t('ask.unsupported', { reason: a.unsupported })}</p>}
          {a.statements.length > 0 ? <Statements items={a.statements} /> : !a.unsupported && <p>{t('ask.noStatements')}</p>}
        </div>
        {a.coverage && <CoverageNote c={a.coverage} />}
        {a.proposal && <ProposalCard p={a.proposal} />}
        <p className="muted">{t(`ask.mode.${a.mode}`)}</p>
      </Card>)}
    </div>
    {busy && <p role="status">{t('ask.thinking')}</p>}
    {error !== null && <p role="alert" className="notice warn">{t('common.actionFailed', { message: errorText(error, t) })}</p>}
    <form className="row end ask" onSubmit={submit}>
      <label className="field grow"><span>{t('ask.question')}</span><input name="question" placeholder={t('ask.hint')} autoComplete="off" maxLength={1000} required /></label>
      <button type="submit" className="primary" disabled={busy}>{t('ask.send')}</button>
    </form>
  </Page>;
}

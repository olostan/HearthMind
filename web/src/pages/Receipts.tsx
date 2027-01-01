import { useState, type FormEvent } from 'react';
import { useQuery } from '@tanstack/react-query';
import { api } from '../api/client';
import type { List, Receipt, ReceiptLine } from '../api/types';
import { ActionStatus, Card, ConfirmButton, Field, Loaded, Modal, Page, useAction } from '../components/ui';
import { useI18n } from '../i18n';
import { atTime, today } from '../lib/format';

const MAX_BYTES = 10 * 1024 * 1024;
const AFFECTED = ['receipts', 'notes', 'supplies', 'insights', 'digest', 'chat-sessions'];

function Upload() {
  const { t } = useI18n();
  const [form, setForm] = useState(0);
  const [problem, setProblem] = useState('');
  const upload = useAction((file: File) => api('/receipts', { method: 'POST', raw: file }).then(() => setForm((n) => n + 1)), ['receipts']);
  function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const file = new FormData(e.currentTarget).get('photo');
    if (!(file instanceof File) || !file.size) return;
    if (!['image/jpeg', 'image/png'].includes(file.type) || file.size > MAX_BYTES) { setProblem(t('receipts.badFile')); return; }
    setProblem('');
    upload.mutate(file);
  }
  return <Card title={t('receipts.add')}>
    <p className="muted">{t('receipts.intro')}</p>
    <form key={form} onSubmit={submit}>
      <Field label={t('receipts.photo')}><input type="file" name="photo" accept="image/jpeg,image/png" required /></Field>
      <button type="submit" className="primary" disabled={upload.isPending}>{t('receipts.upload')}</button>
    </form>
    {problem && <p role="alert" className="notice warn">{problem}</p>}
    <ActionStatus m={upload} ok={t('receipts.uploaded')} />
  </Card>;
}

interface Row extends ReceiptLine { key: number }

function Lines({ receipt, busy, onConfirm }: {
  receipt: Receipt; busy: boolean; onConfirm: (body: unknown) => void;
}) {
  const { t } = useI18n();
  const [rows, setRows] = useState<Row[]>(() => (receipt.items ?? []).map((l, key) => ({ ...l, key })));
  const [next, setNext] = useState(rows.length);
  const original = receipt.purchased_at ? today(new Date(receipt.purchased_at)) : '';
  const [date, setDate] = useState(original);
  const change = (key: number, patch: Partial<Row>) => setRows((all) => all.map((r) => (r.key === key ? { ...r, ...patch } : r)));
  const items = rows.filter((r) => r.name.trim()).map((r) => ({
    name: r.name.trim(), ...(r.quantity_text?.trim() ? { quantity_text: r.quantity_text.trim() } : {}),
  }));
  const low = rows.filter((r) => r.low_confidence).length;
  return <form onSubmit={(e) => {
    e.preventDefault();
    // An untouched date keeps the time the server already has.
    onConfirm({ items, ...(date && date !== original ? { purchased_at: atTime(date, '12:00') } : {}) });
  }}>
    {low > 0 && <p className="notice warn">{t('receipts.lowCount', { n: low })}</p>}
    {rows.length === 0 && <p>{t('receipts.noLines')}</p>}
    <ol className="plain">
      {rows.map((r, i) => <li key={r.key} className={`receipt-line ${r.low_confidence ? 'low' : ''}`}>
        {r.low_confidence && <strong className="block">{t('receipts.low')}</strong>}
        <div className="row end">
          <label className="field grow"><span>{t('receipts.item', { n: i + 1 })}</span>
            <input value={r.name} maxLength={80} onChange={(e) => change(r.key, { name: e.target.value })} /></label>
          <label className="field"><span>{t('receipts.quantity', { n: i + 1 })}</span>
            <input value={r.quantity_text ?? ''} maxLength={40} onChange={(e) => change(r.key, { quantity_text: e.target.value })} /></label>
          <button type="button" aria-label={t('receipts.removeLine', { n: i + 1 })} onClick={() => setRows(rows.filter((x) => x.key !== r.key))}>{t('receipts.remove')}</button>
        </div>
        {(r.raw || r.price) && <p className="muted">
          {r.raw && <>{t('receipts.raw', { text: r.raw })}</>}
          {r.price && <> · {t('receipts.price', { price: r.price })}</>}
        </p>}
      </li>)}
    </ol>
    <button type="button" onClick={() => { setRows([...rows, { key: next, name: '', raw: '', low_confidence: false }]); setNext(next + 1); }}>{t('receipts.addLine')}</button>
    <Field label={t('receipts.date')}><input type="date" value={date} onChange={(e) => setDate(e.target.value)} /></Field>
    <p className="muted">{t('receipts.confirm.help')}</p>
    <button type="submit" className="primary" disabled={busy || items.length === 0}>
      {receipt.state === 'confirmed' ? t('receipts.update') : t('receipts.confirm')}
    </button>
  </form>;
}

function ReceiptCard({ receipt: r }: { receipt: Receipt }) {
  const { t, dateTime } = useI18n();
  const [image, setImage] = useState(false);
  const confirm = useAction((body: unknown) => api(`/receipts/${r.id}/confirm`, { method: 'POST', body }), AFFECTED);
  const remove = useAction(() => api(`/receipts/${r.id}`, { method: 'DELETE' }), AFFECTED);
  const title = t('receipts.title', { when: dateTime(r.created_at) });
  return <Card title={title}>
    <p><span className="chip">{t(`receipts.state.${r.state}`)}</span> <span className="muted">{r.author}
      {' · '}{t('receipts.purchased', { when: r.purchased_at ? dateTime(r.purchased_at) : t('common.unknown') })}</span></p>
    <div className="row">
      <button type="button" onClick={() => setImage(true)}>{t('receipts.view')}</button>
      <ConfirmButton danger label={t('receipts.delete')} message={t('receipts.delete.confirm')} disabled={remove.isPending} onConfirm={() => remove.mutate()} />
    </div>
    {r.state === 'pending'
      ? <p role="status">{t('receipts.pending')}</p>
      : <>
        {r.state === 'failed' && <p className="notice warn">{t('receipts.failed')}</p>}
        <details open={r.state !== 'confirmed'}>
          <summary>{t('receipts.lines')}</summary>
          <Lines key={`${r.state}:${r.note_id}`} receipt={r} busy={confirm.isPending} onConfirm={(b) => confirm.mutate(b)} />
        </details>
      </>}
    <ActionStatus m={confirm} ok={t('receipts.confirmed')} />
    <ActionStatus m={remove} ok={t('common.accepted')} />
    {image && <Modal title={title} onClose={() => setImage(false)}>
      <img className="receipt-image" src={`/api/v1/receipts/${r.id}/image`} alt={t('receipts.alt', { when: dateTime(r.created_at) })} />
    </Modal>}
  </Card>;
}

export function ReceiptsPage() {
  const { t } = useI18n();
  // Live updates arrive by event; the interval covers a missed one while reading.
  const q = useQuery({
    queryKey: ['receipts'], queryFn: () => api<List<Receipt>>('/receipts'),
    refetchInterval: (s) => (s.state.data?.items.some((r) => r.state === 'pending') ? 15_000 : false),
  });
  return <Page title={t('nav.receipts')}>
    <Upload />
    <Loaded q={q}>{(l) => l.items.length === 0 ? <p>{t('receipts.empty')}</p>
      : <div className="grid">{l.items.map((r) => <ReceiptCard key={r.id} receipt={r} />)}</div>}</Loaded>
  </Page>;
}

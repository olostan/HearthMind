import { useState, type FormEvent } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Link } from 'react-router';
import { api } from '../api/client';
import type { List, Note, NoteKind, Supply } from '../api/types';
import { ActionStatus, Card, Field, Loaded, Modal, Page, useAction } from '../components/ui';
import { useI18n } from '../i18n';
import { parseItems } from '../lib/format';

const KINDS: NoteKind[] = ['bought', 'ran_out', 'receipt', 'note'];
const itemLines = (n: Note) => (n.items ?? []).map((i) => (i.quantity_text ? `${i.name}, ${i.quantity_text}` : i.name)).join('\n');

function NoteForm({ note, onDone }: { note?: Note; onDone?: () => void }) {
  const { t } = useI18n();
  const [form, setForm] = useState(0);
  const save = useAction((body: unknown) => api(note ? `/notes/${note.id}/revise` : '/notes', { method: 'POST', body })
    .then(() => { setForm((n) => n + 1); onDone?.(); }), ['notes', 'supplies', 'insights', 'digest']);
  function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const f = new FormData(e.currentTarget);
    const text = String(f.get('text')).trim(), items = parseItems(String(f.get('items')));
    save.mutate(note ? { text, items } : { kind: f.get('kind'), text, ...(items.length ? { items } : {}) });
  }
  return <>
    <form key={form} onSubmit={submit}>
      {!note && <Field label={t('notes.kind')}><select name="kind">
        {KINDS.map((k) => <option key={k} value={k}>{t(`notekind.${k}`)}</option>)}
      </select></Field>}
      <Field label={t('notes.text')}><textarea name="text" rows={2} defaultValue={note?.text} required /></Field>
      <Field label={t('notes.items')}><textarea name="items" rows={3} defaultValue={note ? itemLines(note) : ''} /></Field>
      <button type="submit" className="primary">{t('notes.save')}</button>
    </form>
    <ActionStatus m={save} />
  </>;
}

export function Supplies() {
  const { t, lang, dateTime } = useI18n();
  const supplies = useQuery({ queryKey: ['supplies', lang], queryFn: () => api<List<Supply>>(`/supplies?language=${lang}`) });
  const notes = useQuery({ queryKey: ['notes'], queryFn: () => api<List<Note>>('/notes') });
  const [editing, setEditing] = useState<Note | null>(null);
  return <Page title={t('nav.supplies')}>
    <div className="columns">
      <div>
        <Card title={t('supplies.title')}>
          <p className="muted">{t('supplies.intro')}</p>
          <p><Link to="/receipts">{t('supplies.receipts')}</Link></p>
          <Loaded q={supplies}>{(l) => l.items.length === 0 ? <p>{t('supplies.empty')}</p> : <ul className="plain">
            {l.items.map((s) => <li key={s.name} className="item">
              <strong>{s.name}</strong>: <span className={`chip supply-${s.status}`}>{t(`supply.${s.status}`)}</span>
              <span className="muted block">{t(`basis.${s.basis}`)}{s.since ? ` · ${dateTime(s.since)}` : ''}</span>
              <span className="block">{s.explanation}</span>
            </li>)}
          </ul>}</Loaded>
        </Card>
      </div>
      <div>
        <Card title={t('notes.add')}><NoteForm /></Card>
        <Card title={t('notes.list')}>
          <Loaded q={notes}>{(l) => l.items.length === 0 ? <p>{t('notes.empty')}</p> : <ul className="plain">
            {l.items.map((n) => <li key={n.id} className="item">
              <strong>{t(`notekind.${n.kind}`)}</strong> <span className="muted">{dateTime(n.occurred_at)}{n.revision ? ` · ${t('notes.revision', { n: n.revision })}` : ''}</span>
              <span className="block">{n.text}</span>
              <button type="button" onClick={() => setEditing(n)}>{t('notes.revise')}</button>
            </li>)}
          </ul>}</Loaded>
        </Card>
      </div>
    </div>
    {editing && <Modal title={t('notes.revise')} onClose={() => setEditing(null)}><NoteForm note={editing} onDone={() => setEditing(null)} /></Modal>}
  </Page>;
}

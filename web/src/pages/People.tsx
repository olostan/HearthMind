import { useState, type FormEvent } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Link } from 'react-router';
import { api } from '../api/client';
import type { Entity, List } from '../api/types';
import { ActionStatus, Card, Field, Loaded, Page, useAction } from '../components/ui';
import { useI18n } from '../i18n';

export function People() {
  const { t } = useI18n();
  const q = useQuery({ queryKey: ['entities'], queryFn: () => api<List<Entity>>('/entities') });
  const [form, setForm] = useState(0);
  const add = useAction((body: unknown) => api('/entities', { method: 'POST', body }).then(() => setForm((n) => n + 1)), ['entities']);
  function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const f = new FormData(e.currentTarget);
    add.mutate({
      kind: f.get('kind'), name: String(f.get('name')).trim(),
      aliases: String(f.get('aliases')).split(',').map((s) => s.trim()).filter(Boolean),
    });
  }
  return <Page title={t('nav.people')}>
    <Loaded q={q}>{(l) => l.items.length === 0 ? <p>{t('people.empty')}</p> : <ul className="plain grid">
      {l.items.map((e) => <li key={e.id} className="card">
        <Link to={`/people/${e.id}`}>{e.name}</Link>
        <p className="muted">{t(`kind.${e.kind}`)} {e.aliases?.join(', ')}</p>
      </li>)}
    </ul>}</Loaded>
    <Card title={t('people.add')}>
      <form key={form} onSubmit={submit}>
        <Field label={t('people.kind')}><select name="kind">
          <option value="person">{t('kind.person')}</option>
          <option value="pet">{t('kind.pet')}</option>
          <option value="visitor">{t('kind.visitor')}</option>
        </select></Field>
        <Field label={t('people.name')}><input name="name" required maxLength={100} /></Field>
        <Field label={t('people.aliases')}><input name="aliases" /></Field>
        <button type="submit" className="primary">{t('people.add')}</button>
      </form>
      <ActionStatus m={add} />
    </Card>
  </Page>;
}

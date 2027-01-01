import type { FormEvent } from 'react';
import { useQuery } from '@tanstack/react-query';
import { useSearchParams } from 'react-router';
import { api, query } from '../api/client';
import type { SearchResult } from '../api/types';
import { ClipRow } from '../components/domain';
import { Field, Loaded, Page } from '../components/ui';
import { useI18n } from '../i18n';
import { dayEnd, dayStart } from '../lib/format';

export function Search() {
  const { t } = useI18n();
  const [params, setParams] = useSearchParams();
  const term = params.get('q') ?? '', from = params.get('from') ?? '', to = params.get('to') ?? '';
  const q = useQuery({
    queryKey: ['search', term, from, to],
    queryFn: () => api<SearchResult>(`/search${query({ q: term, from: dayStart(from), to: dayEnd(to) })}`),
    enabled: term !== '',
  });
  function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const next = new URLSearchParams();
    for (const [k, v] of new FormData(e.currentTarget)) if (v) next.set(k, String(v));
    setParams(next);
  }
  return <Page title={t('nav.search')}>
    <form className="row end" role="search" onSubmit={submit} key={params.toString()}>
      <label className="field grow"><span>{t('search.query')}</span><input type="search" name="q" defaultValue={term} required /></label>
      <Field label={t('common.from')}><input type="date" name="from" defaultValue={from} /></Field>
      <Field label={t('common.to')}><input type="date" name="to" defaultValue={to} /></Field>
      <button type="submit" className="primary">{t('search.go')}</button>
    </form>
    {term && <Loaded q={q}>{(r) => <>
      <p role="status" className={r.mode === 'lexical' ? 'notice' : 'muted'}>{t(`search.mode.${r.mode}`)}</p>
      {r.items.length === 0 ? <p>{t('search.empty')}</p> : <ul className="plain">
        {r.items.map((x, i) => <li key={i} className="item">
          <ClipRow clip={x.clip} />
          <p><span className="chip">{t(`search.source.${x.source}`)}</span> {x.snippet}</p>
        </li>)}
      </ul>}
    </>}</Loaded>}
  </Page>;
}

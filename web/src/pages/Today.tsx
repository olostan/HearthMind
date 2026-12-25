import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Link } from 'react-router';
import { api } from '../api/client';
import type { Belief, Digest, Insight, List, Overview, Pattern, State, System } from '../api/types';
import { CoverageNote, EvidenceLinks, Statements } from '../components/domain';
import { ActionStatus, Card, Loaded, Page, useAction } from '../components/ui';
import { useI18n } from '../i18n';
import { useSession } from '../Shell';
import { percent, today } from '../lib/format';

function Beliefs({ title, items }: { title: string; items: Belief[] }) {
  const { t, dateTime } = useI18n();
  if (!items.length) return null;
  return <>
    <h3>{title}</h3>
    <ul>{items.map((b, i) => <li key={i}>
      {b.basis && b.status !== 'unknown' && <><span className={`origin origin-${b.basis}`}>{t(`origin.${b.basis}`)}</span>{' '}</>}
      <strong>{b.name}</strong>: {b.status === 'unknown' ? t('common.unknown')
        : typeof b.value === 'string' ? b.value : [b.camera_name, b.location].filter(Boolean).join(', ')}
      <span className="muted"> · {t(`belief.${b.status}`)} · {dateTime(b.observed_at)}{b.status !== 'unknown' && b.basis !== 'user_said' && ` · ${t('common.confidence', { pct: percent(b.confidence) })}`}</span>
      <EvidenceLinks evidence={b.evidence} />
    </li>)}</ul>
  </>;
}

export function Today() {
  const { t, lang, dateTime } = useI18n();
  const [date, setDate] = useState(today());
  const digest = useQuery({ queryKey: ['digest', date, lang], queryFn: () => api<Digest>(`/digest?date=${date}&language=${lang}`), enabled: !!date });
  const insights = useQuery({ queryKey: ['insights', lang], queryFn: () => api<List<Insight>>(`/insights?language=${lang}`) });
  const system = useQuery({ queryKey: ['system'], queryFn: () => api<System>('/system') });
  const state = useQuery({ queryKey: ['state'], queryFn: () => api<State>('/state') });
  const patterns = useQuery({ queryKey: ['patterns'], queryFn: () => api<List<Pattern>>('/patterns') });
  const dismiss = useAction((id: string) => api(`/insights/${id}/dismiss`, { method: 'POST' }), ['insights']);

  const { admin } = useSession();
  const overview = useQuery({ queryKey: ['overview'], enabled: admin, queryFn: () => api<Overview>('/overview') });
  const unfinished = overview.data && (overview.data.clips === 0 || overview.data.people === 0 || overview.data.recognised === 0);
  return <Page title={t('nav.today')}>
    {unfinished && <p className="notice"><Link to="/setup">{t('today.finishSetup')}</Link></p>}
    <div className="columns">
      <div>
        <Card title={t('today.attention')}>
          <Loaded q={system}>{(s) => s.alerts.length === 0 ? <p>{t('today.noAlerts')}</p> : <ul>
            {s.alerts.map((a) => <li key={a.code} className={`alert severity-${a.severity}`}>
              <strong>{a.severity}</strong>: {a.message} <span className="muted">{dateTime(a.since)}</span>
            </li>)}
          </ul>}</Loaded>
        </Card>
        <Card title={t('today.digest')}>
          <label className="field"><span>{t('today.date')}</span><input type="date" value={date} onChange={(e) => setDate(e.target.value)} /></label>
          <Loaded q={digest}>{(d) => <>
            {d.lines.length === 0 ? <p>{t('today.noDigest')}</p> : <Statements items={d.lines} />}
            {d.coverage && <CoverageNote c={d.coverage} />}
          </>}</Loaded>
        </Card>
      </div>
      <div>
        <Card title={t('today.insights')}>
          <Loaded q={insights}>{(l) => l.items.length === 0 ? <p>{t('today.noInsights')}</p> : <ul className="plain">
            {l.items.map((i) => <li key={i.id} className="item">
              <h3>{i.title}</h3>
              <p>{i.body}</p>
              <p className="muted">{t('origin.inferred')} · {t('common.confidence', { pct: percent(i.confidence) })} · {dateTime(i.created_at)}</p>
              <EvidenceLinks evidence={i.evidence} />
              <button type="button" onClick={() => dismiss.mutate(i.id)}>{t('today.dismiss')}</button>
            </li>)}
          </ul>}</Loaded>
          <ActionStatus m={dismiss} />
        </Card>
        <Card title={t('today.state')}>
          <Loaded q={state}>{(s) => s.presence.length + s.last_seen.length === 0 ? <p>{t('today.noState')}</p> : <>
            <Beliefs title={t('belief.presence')} items={s.presence} />
            <Beliefs title={t('belief.lastSeen')} items={s.last_seen} />
          </>}</Loaded>
        </Card>
        <Card title={t('today.patterns')}>
          <Loaded q={patterns}>{(p) => p.items.length === 0 ? <p>{t('today.noPatterns')}</p> : <ul>
            {p.items.map((x) => <li key={x.id}>
              <strong>{x.subject}</strong> · {x.kind}: <code>{typeof x.result === 'string' ? x.result : JSON.stringify(x.result)}</code>
              <span className="muted block">{t('pattern.meta', { method: x.method, n: x.n, window: x.window_days, eligible: x.eligible_days })}</span>
            </li>)}
          </ul>}</Loaded>
        </Card>
      </div>
    </div>
  </Page>;
}

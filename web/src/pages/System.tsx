import { useQuery } from '@tanstack/react-query';
import { api } from '../api/client';
import type { Job, List, System } from '../api/types';
import { ActionStatus, Card, Loaded, Page, useAction } from '../components/ui';
import { useI18n } from '../i18n';
import { useSession } from '../Shell';
import { age, bytes } from '../lib/format';
import { BatchReprocess, CoverageCard, Processors } from '../components/operations';

export function SystemPage() {
  const { t, dateTime } = useI18n();
  const { admin } = useSession();
  const q = useQuery({ queryKey: ['system'], queryFn: () => api<System>('/system'), refetchInterval: 30_000 });
  const failed = useQuery({ queryKey: ['jobs'], queryFn: () => api<List<Job>>('/jobs?state=PERMANENT_FAILURE') });
  const retry = useAction((id: string) => api(`/jobs/${id}/retry`, { method: 'POST' }), ['jobs', 'system']);
  return <Page title={t('nav.system')}>
    <Loaded q={q}>{(s) => <div className="columns">
      <div>
        <Card title={t('system.alerts')}>
          {s.alerts.length === 0 ? <p>{t('today.noAlerts')}</p> : <ul>
            {s.alerts.map((a) => <li key={a.code} className={`alert severity-${a.severity}`}><strong>{a.severity}</strong>: {a.message} <span className="muted">{dateTime(a.since)}</span></li>)}
          </ul>}
        </Card>
        <Card title={t('system.jobs')}>
          {s.jobs.length === 0 ? <p>{t('system.noJobs')}</p> : <div className="scroll" tabIndex={0} role="region" aria-label={t('system.jobs')}>
            <table>
              <thead><tr>
                <th scope="col">{t('system.col.processor')}</th><th scope="col">{t('system.col.state')}</th><th scope="col">{t('system.col.count')}</th>
                <th scope="col">{t('system.col.blocked')}</th><th scope="col">{t('system.col.age')}</th>
              </tr></thead>
              <tbody>{s.jobs.map((j, i) => <tr key={i}>
                <td>{j.processor}</td><td>{j.state}</td><td>{j.count}</td><td>{j.blocked_reason ?? '—'}</td><td>{age(j.oldest_age_s)}</td>
              </tr>)}</tbody>
            </table>
          </div>}
        </Card>
        <Card title={t('system.failed')}>
          <Loaded q={failed}>{(l) => l.items.length === 0 ? <p>{t('system.noFailed')}</p> : <ul className="plain">
            {l.items.map((j) => <li key={j.id} className="item">
              {j.processor} · {j.state} {j.last_error && <span className="muted">· {j.last_error}</span>}
              {admin && <button type="button" onClick={() => retry.mutate(j.id)}>{t('system.retry')}</button>}
            </li>)}
          </ul>}</Loaded>
          <ActionStatus m={retry} />
        </Card>
      </div>
      <div>
        <Card title={t('system.storage')}>
          <p>{t('system.assets', { n: s.storage.assets, size: bytes(s.storage.bytes) })}</p>
          <ul>{s.storage.volumes.map((v) => <li key={v.name}>
            <strong>{v.name}</strong> · {v.state} · {t('system.free', { free: bytes(v.free_bytes), total: bytes(v.total_bytes) })}
            <span className="block">{v.days_to_full == null ? t('system.daysUnknown') : t('system.daysToFull', { n: v.days_to_full })}</span>
            {v.total_bytes > 0 && <meter className="block" aria-label={v.name} min={0} max={v.total_bytes} value={v.total_bytes - v.free_bytes} />}
          </li>)}</ul>
        </Card>
        <Card title={t('system.adapter')}>
          <p>{s.adapter.last_scan_at ? t('system.lastScan', { when: dateTime(s.adapter.last_scan_at) }) : t('system.neverScan')}</p>
          {s.adapter.last_error && <p className="notice warn">{s.adapter.last_error}</p>}
        </Card>
        <Card title={t('system.compute')}><p>{s.compute.coordinator}: {s.compute.status}</p></Card>
        <Card title={t('system.models')}>
          <ul>{s.models.map((m) => <li key={m.role}>
            <strong>{m.role}</strong>: <span className="chip">{m.status}</span> {m.model ?? '—'} {m.detail && <span className="muted block">{m.detail}</span>}
          </li>)}</ul>
        </Card>
        <p className="muted">{t('system.version', { v: s.version })}</p>
      </div>
    </div>}</Loaded>
    <CoverageCard />
    <Processors />
    {admin && <BatchReprocess />}
  </Page>;
}

import { useQuery } from '@tanstack/react-query';
import { Link } from 'react-router';
import { api } from '../api/client';
import type { Policy, Transparency } from '../api/types';
import { Card, Loaded, Page } from '../components/ui';
import { useI18n, type Key } from '../i18n';

export const DIMENSIONS: (keyof Policy)[] = ['capture', 'analysis', 'identity', 'audio', 'describe', 'export', 'cloud_text'];
const STEPS = ['probe', 'perceive', 'transcribe', 'identify', 'describe'];

function Report({ r }: { r: Transparency }) {
  const { t } = useI18n();
  const yes = (v: boolean) => t(v ? 'common.yes' : 'common.no');
  const cameras = r.cameras ?? [], subjects = r.subjects ?? [];
  const cloud = r.outbound.cloud;
  return <>
    <Card title={t('transparency.outbound')}>
      <dl className="facts">
        <dt>{t('transparency.push')}</dt><dd>{t(r.outbound.push ? 'transparency.push.on' : 'transparency.off')}</dd>
        <dt>{t('cloud.title')}</dt>
        <dd>{!cloud.configured ? t('cloud.notConfigured') : cloud.enabled ? t('cloud.on', { provider: cloud.provider, model: cloud.model }) : t('cloud.off')}</dd>
        <dt>{t('transparency.localModel')}</dt><dd>{yes(r.local_model_server)}</dd>
        <dt>{t('transparency.backup')}</dt>
        <dd>{!r.backup.configured ? t('transparency.backup.off') : r.backup.include_evidence ? t('transparency.backup.all') : t('transparency.backup.records')}</dd>
        <dt>{t('transparency.visitors')}</dt><dd>{t('transparency.visitors.hours', { hours: r.retention.visitor_retention_hours })}</dd>
      </dl>
    </Card>
    <h2>{t('privacy.cameras')}</h2>
    {cameras.length === 0 ? <p>{t('privacy.noCameras')}</p> : <div className="grid">
      {cameras.map((c) => <Card key={c.id} title={c.name}>
        <dl className="facts">
          <dt>{t('transparency.processing')}</dt>
          <dd>{c.processing?.length ? c.processing.map((s) => (STEPS.includes(s) ? t(`step.${s}` as Key) : s)).join(', ') : t('common.none')}</dd>
          <dt>{t('transparency.allowed')}</dt>
          <dd>{DIMENSIONS.filter((d) => c.policy[d]).map((d) => t(`policy.${d}`)).join(', ') || t('common.none')}</dd>
          <dt>{t('transparency.retention')}</dt>
          <dd>{c.retain_days ? t('retention.days', { n: c.retain_days }) : t('retention.forever')}</dd>
          <dt>{t('privacy.masks')}</dt><dd>{t('privacy.masks.count', { n: c.masks?.length ?? 0 })}</dd>
        </dl>
      </Card>)}
    </div>}
    <Card title={t('transparency.subjects')}>
      {subjects.length === 0 ? <p>{t('people.empty')}</p> : <ul className="plain">
        {subjects.map((s) => <li key={s.id} className="item">
          <Link to={`/people/${s.id}`}>{s.name}</Link> <span className="muted">{t(`kind.${s.kind}`)} · {t('transparency.samples', { n: s.samples })}</span>
          {s.no_identify && <span className="chip">{t('entity.noIdentify')}</span>}{' '}
          {s.no_routines && <span className="chip">{t('entity.noRoutines')}</span>}
        </li>)}
      </ul>}
    </Card>
  </>;
}

export function TransparencyPage() {
  const { t } = useI18n();
  const q = useQuery({ queryKey: ['transparency'], queryFn: () => api<Transparency>('/transparency') });
  return <Page title={t('transparency.title')}>
    <p>{t('transparency.intro')} <Link to="/privacy">{t('transparency.change')}</Link></p>
    <Loaded q={q}>{(r) => <Report r={r} />}</Loaded>
  </Page>;
}

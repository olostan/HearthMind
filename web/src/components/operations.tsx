import { useState, type FormEvent } from 'react';
import { useQuery } from '@tanstack/react-query';
import { api, query } from '../api/client';
import type { Camera, Coverage, List, ProcessorInfo } from '../api/types';
import { useI18n, type Key } from '../i18n';
import { dayEnd, dayStart } from '../lib/format';
import { ActionStatus, Card, Field, Loaded, Modal, useAction } from './ui';

const STEPS = ['probe', 'perceive', 'transcribe', 'identify', 'describe'] as const;
const useCameras = () => useQuery({ queryKey: ['cameras'], queryFn: () => api<List<Camera>>('/cameras') });

function CameraSelect({ cameras }: { cameras: Camera[] }) {
  const { t } = useI18n();
  return <Field label={t('timeline.camera')}><select name="camera">
    <option value="">{t('common.all')}</option>
    {cameras.map((c) => <option key={c.id} value={c.id}>{c.name}</option>)}
  </select></Field>;
}

export function CoverageCard() {
  const { t, dateTime } = useI18n();
  const cameras = useCameras();
  const [filter, setFilter] = useState({ from: '', to: '', camera: '' });
  const q = useQuery({
    queryKey: ['coverage', filter],
    queryFn: () => api<List<Coverage>>(`/coverage${query({ from: dayStart(filter.from), to: dayEnd(filter.to), camera: filter.camera })}`),
  });
  return <Card title={t('coverage.title')}>
    <p className="muted">{t('coverage.help')}</p>
    <form className="row end" onSubmit={(e: FormEvent<HTMLFormElement>) => {
      e.preventDefault();
      const f = new FormData(e.currentTarget);
      setFilter({ from: String(f.get('from')), to: String(f.get('to')), camera: String(f.get('camera')) });
    }}>
      <Field label={t('common.from')}><input type="date" name="from" /></Field>
      <Field label={t('common.to')}><input type="date" name="to" /></Field>
      <CameraSelect cameras={cameras.data?.items ?? []} />
      <button type="submit">{t('coverage.show')}</button>
    </form>
    <Loaded q={q}>{(l) => l.items.length === 0 ? <p>{t('timeline.coverageNone')}</p> : <ul className="coverage-list" tabIndex={0} aria-label={t('coverage.title')}>
      {l.items.map((c, i) => <li key={i} className={`cov cov-${c.kind}`}>
        <strong>{t(`coverage.${c.kind}`)}</strong> · {c.camera_name} · {dateTime(c.from)} – {dateTime(c.to)}
        {c.detail && <span className="muted"> · {c.detail}</span>}
      </li>)}
    </ul>}</Loaded>
  </Card>;
}

export function Processors() {
  const { t } = useI18n();
  const q = useQuery({ queryKey: ['processors'], queryFn: () => api<List<ProcessorInfo>>('/processors') });
  return <Card title={t('processors.title')}>
    <Loaded q={q}>{(l) => l.items.length === 0 ? <p>{t('processors.empty')}</p>
      : <div className="scroll" tabIndex={0} role="region" aria-label={t('processors.title')}>
        <table>
          <thead><tr>
            <th scope="col">{t('system.col.processor')}</th><th scope="col">{t('processors.version')}</th><th scope="col">{t('processors.model')}</th>
            <th scope="col">{t('processors.config')}</th><th scope="col">{t('processors.results')}</th>
          </tr></thead>
          <tbody>{l.items.map((p) => <tr key={p.name}>
            <th scope="row">{p.name}</th><td>{p.version}</td><td>{p.model_rev || '—'}</td><td><code>{p.config_hash.slice(0, 12)}</code></td>
            <td>{p.used?.length ? p.used.map((u) => <span key={`${u.version}:${u.model_rev}`} className="block">
              {t('processors.used', { version: u.version, model: u.model_rev || '—', current: u.current_results, old: u.old_results })}
            </span>) : t('processors.unused')}</td>
          </tr>)}</tbody>
        </table>
      </div>}</Loaded>
  </Card>;
}

export function BatchReprocess() {
  const { t } = useI18n();
  const cameras = useCameras();
  const [pending, setPending] = useState<Record<string, unknown> | null>(null);
  const [problem, setProblem] = useState(false);
  const [queued, setQueued] = useState(0);
  const run = useAction((body: unknown) => api<{ queued: number }>('/reprocess', { method: 'POST', body }).then((r) => setQueued(r.queued)), ['system', 'jobs']);
  function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const f = new FormData(e.currentTarget);
    const processors = f.getAll('processors').map(String);
    setProblem(!processors.length);
    if (!processors.length) return;
    const from = dayStart(String(f.get('from'))), to = dayEnd(String(f.get('to')));
    const camera = String(f.get('camera')), below = String(f.get('below')), limit = String(f.get('limit'));
    setPending({
      processors, ...(camera ? { camera } : {}), ...(from ? { from } : {}), ...(to ? { to } : {}),
      ...(below ? { below_confidence: Number(below) / 100 } : {}), ...(limit ? { limit: Number(limit) } : {}),
    });
  }
  return <Card title={t('reprocess.title')}>
    <p className="muted">{t('reprocess.help')}</p>
    <form onSubmit={submit}>
      <fieldset>
        <legend>{t('reprocess.steps')}</legend>
        {STEPS.map((s) => <label key={s} className="check">
          <input type="checkbox" name="processors" value={s} />
          <span>{t(`step.${s}` as Key)}</span>
        </label>)}
      </fieldset>
      <div className="row end">
        <CameraSelect cameras={cameras.data?.items ?? []} />
        <Field label={t('common.from')}><input type="date" name="from" /></Field>
        <Field label={t('common.to')}><input type="date" name="to" /></Field>
        <Field label={t('reprocess.below')}><input type="number" name="below" min={1} max={100} /></Field>
        <Field label={t('reprocess.limit')}><input type="number" name="limit" min={1} max={500} defaultValue={100} /></Field>
      </div>
      {problem && <p role="alert" className="notice warn">{t('reprocess.choose')}</p>}
      <button type="submit" className="primary" disabled={run.isPending}>{t('reprocess.submit')}</button>
    </form>
    <ActionStatus m={run} ok={t('reprocess.queued', { n: queued })} />
    {pending && <Modal title={t('reprocess.submit')} onClose={() => setPending(null)}>
      <p>{t('reprocess.confirm', { n: Number(pending.limit ?? 500) })}</p>
      <div className="row">
        <button type="button" className="primary" onClick={() => { run.mutate(pending); setPending(null); }}>{t('common.confirm')}</button>
        <button type="button" onClick={() => setPending(null)}>{t('common.cancel')}</button>
      </div>
    </Modal>}
  </Card>;
}

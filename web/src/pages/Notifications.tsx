import type { FormEvent } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Link } from 'react-router';
import { api } from '../api/client';
import type { List, Notification, Preferences, PushKey } from '../api/types';
import { ActionStatus, Card, Field, Loaded, Page, useAction } from '../components/ui';
import { useI18n } from '../i18n';
import { pushState, subscribePush, unsubscribePush } from '../lib/push';

const MUTABLE = ['restock', 'routine_missing', 'unused_supply'] as const;
const TARGET = { insight: '/', digest: '/', alert: '/system' } as const;

function PushCard() {
  const { t } = useI18n();
  const key = useQuery({ queryKey: ['push-key'], queryFn: () => api<PushKey>('/push/key') });
  const state = useQuery({ queryKey: ['push-state'], queryFn: pushState });
  const change = useAction(async (on: boolean) => { if (on) await subscribePush(key.data!.public_key); else await unsubscribePush(); }, ['push-state']);
  return <Card title={t('push.title')}>
    <p className="muted">{t('push.intro')}</p>
    <Loaded q={key}>{(k) => !k.enabled ? <p className="notice">{t('push.disabled')}</p> : <Loaded q={state}>{(s) => <>
      <p><strong>{t(`push.state.${s}`)}</strong></p>
      {(s === 'off' || s === 'on') && <button type="button" className={s === 'off' ? 'primary' : ''} disabled={change.isPending}
        onClick={() => change.mutate(s === 'off')}>{s === 'off' ? t('push.subscribe') : t('push.unsubscribe')}</button>}
    </>}</Loaded>}</Loaded>
    <ActionStatus m={change} />
  </Card>;
}

function PreferencesForm({ prefs }: { prefs: Preferences }) {
  const { t } = useI18n();
  const save = useAction((body: Preferences) => api('/notifications/preferences', { method: 'PUT', body }), ['notification-prefs']);
  function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const f = new FormData(e.currentTarget);
    save.mutate({
      quiet_from: String(f.get('quiet_from')), quiet_to: String(f.get('quiet_to')),
      muted: f.getAll('muted').map(String), digest_time: String(f.get('digest_time') ?? ''),
    });
  }
  return <>
    <form onSubmit={submit}>
      <fieldset>
        <legend>{t('prefs.quiet')}</legend>
        <p className="muted">{t('prefs.quiet.help')}</p>
        <div className="row">
          <Field label={t('common.from')}><input type="time" name="quiet_from" defaultValue={prefs.quiet_from} required /></Field>
          <Field label={t('common.to')}><input type="time" name="quiet_to" defaultValue={prefs.quiet_to} required /></Field>
        </div>
      </fieldset>
      <fieldset>
        <legend>{t('prefs.muted')}</legend>
        {MUTABLE.map((k) => <label key={k} className="check">
          <input type="checkbox" name="muted" value={k} defaultChecked={prefs.muted?.includes(k)} />
          <span>{t(`insight.${k}`)}</span>
        </label>)}
      </fieldset>
      <Field label={t('prefs.digest')}><input type="time" name="digest_time" defaultValue={prefs.digest_time} /></Field>
      <button type="submit" className="primary" disabled={save.isPending}>{t('common.save')}</button>
    </form>
    <ActionStatus m={save} ok={t('prefs.saved')} />
  </>;
}

export function NotificationsPage() {
  const { t, lang, dateTime } = useI18n();
  const list = useQuery({ queryKey: ['notifications', lang], queryFn: () => api<List<Notification>>(`/notifications?language=${lang}`), refetchInterval: 60_000 });
  const prefs = useQuery({ queryKey: ['notification-prefs'], queryFn: () => api<Preferences>('/notifications/preferences') });
  return <Page title={t('nav.notifications')}>
    <div className="columns">
      <div>
        <Card title={t('notif.recent')}>
          <Loaded q={list}>{(l) => l.items.length === 0 ? <p>{t('notif.empty')}</p> : <ul className="plain">
            {l.items.map((n) => <li key={n.id} className="item">
              <Link to={TARGET[n.class] ?? '/'}>{n.title || t(`notif.class.${n.class}`)}</Link>
              <span className="muted block">
                {t(`notif.class.${n.class}`)} · {dateTime(n.created_at)}
                {n.class === 'alert' && ` · ${n.kind} (${n.ref})`}
              </span>
            </li>)}
          </ul>}</Loaded>
        </Card>
      </div>
      <div>
        <PushCard />
        <Card title={t('prefs.title')}>
          <Loaded q={prefs}>{(p) => <PreferencesForm prefs={p} />}</Loaded>
        </Card>
      </div>
    </div>
  </Page>;
}

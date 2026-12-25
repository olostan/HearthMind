import { useQuery } from '@tanstack/react-query';
import { Link } from 'react-router';
import { api } from '../api/client';
import type { Check, List } from '../api/types';
import { ActionStatus, Card, Loaded, Page, useAction } from '../components/ui';
import { useI18n, type Key } from '../i18n';
import { useSession } from '../Shell';

const GROUPS = ['fail', 'warn', 'info', 'ok'] as const;

export function CheckPage() {
  const { t } = useI18n();
  const { admin } = useSession();
  const q = useQuery({ queryKey: ['diagnostics'], enabled: admin, queryFn: () => api<List<Check>>('/diagnostics'), refetchInterval: 15_000 });
  const retry = useAction(() => api('/diagnostics/retry', { method: 'POST' }), ['diagnostics', 'overview', 'system']);
  if (!admin) return <Page title={t('nav.check')}><p>{t('privacy.adminOnly')}</p></Page>;
  return <Page title={t('nav.check')} actions={<button type="button" onClick={() => q.refetch()} disabled={q.isFetching}>{t('check.again')}</button>}>
    <Loaded q={q}>{(l) => <>
      {GROUPS.map((status) => {
        const items = l.items.filter((c) => c.status === status);
        if (items.length === 0) return null;
        return <Card key={status} title={t(`check.group.${status}`)}>
          <ul className="plain">{items.map((c, i) => <li key={i} className={`item check-line check-${status}`}>
            <span>{t(`check.${c.code}` as Key, c.params as Record<string, string | number>)}</span>
            {c.fix === 'retry' && <button type="button" disabled={retry.isPending} onClick={() => retry.mutate()}>{t('check.retry')}</button>}
            {c.fix && c.fix !== 'retry' && <Link to={c.fix}>{t(status === 'ok' ? 'check.change' : 'check.fix')}</Link>}
          </li>)}</ul>
        </Card>;
      })}
      <ActionStatus m={retry} />
    </>}</Loaded>
  </Page>;
}

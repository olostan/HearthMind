import { useState, type FormEvent } from 'react';
import { api, ApiError } from '../api/client';
import type { Session } from '../api/types';
import { errorText, Field } from '../components/ui';
import { useI18n } from '../i18n';
import { LanguageSelect } from '../Shell';

export function Login({ onSession }: { onSession: (s: Session) => void }) {
  const { t } = useI18n();
  const [error, setError] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);
  async function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const f = new FormData(e.currentTarget);
    setBusy(true); setError(null);
    try {
      onSession(await api<Session>('/auth/login', { method: 'POST', body: { name: f.get('name'), password: f.get('password') } }));
    } catch (err) { setError(err); setBusy(false); }
  }
  const status = error instanceof ApiError ? error.status : null;
  return <main className="login">
    <h1>HearthMind</h1>
    <form className="card" onSubmit={submit}>
      <h2>{t('login.title')}</h2>
      <Field label={t('login.name')}><input name="name" autoComplete="username" required /></Field>
      <Field label={t('login.password')}><input name="password" type="password" autoComplete="current-password" required /></Field>
      {error !== null && <p role="alert" className="notice warn">
        {status === 401 ? t('login.failed') : status === 429 ? t('login.limited') : errorText(error, t)}
      </p>}
      <button type="submit" className="primary" disabled={busy}>{t('login.submit')}</button>
      <LanguageSelect />
    </form>
  </main>;
}

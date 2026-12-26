import { useEffect, useId, useRef, useState, type ReactNode } from 'react';
import { useMutation, useQueryClient, type UseQueryResult } from '@tanstack/react-query';
import { ApiError } from '../api/client';
import { useI18n } from '../i18n';

export function errorText(e: unknown, t: ReturnType<typeof useI18n>['t']): string {
  if (e instanceof ApiError) return e.status === 0 ? t('common.network') : e.message;
  return String(e);
}

export function Loaded<T>({ q, children }: { q: UseQueryResult<T>; children: (data: T) => ReactNode }) {
  const { t } = useI18n();
  if (q.data !== undefined) {
    return <>
      {q.isError && <p role="alert" className="notice warn">{t('common.error')} {errorText(q.error, t)}</p>}
      {children(q.data)}
    </>;
  }
  if (q.isError) {
    return <div role="alert" className="notice warn">
      <p>{t('common.error')} {errorText(q.error, t)}</p>
      <button type="button" onClick={() => q.refetch()}>{t('common.retry')}</button>
    </div>;
  }
  return <p role="status">{t('common.loading')}</p>;
}

/** Mutation that refetches affected data and reports success or failure truthfully. */
export function useAction<V = void>(fn: (v: V) => Promise<unknown>, invalidate: string[] = []) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: fn,
    onSuccess: () => Promise.all(invalidate.map((k) => qc.invalidateQueries({ queryKey: [k] }))),
  });
}

export function ActionStatus({ m, ok }: { m: { isError: boolean; isSuccess: boolean; error: unknown }; ok?: string }) {
  const { t } = useI18n();
  if (m.isError) return <p role="alert" className="notice warn">{t('common.actionFailed', { message: errorText(m.error, t) })}</p>;
  return <p role="status" className="status">{m.isSuccess ? (ok ?? t('common.done')) : ''}</p>;
}

export function Page({ title, children, actions }: { title: string; children: ReactNode; actions?: ReactNode }) {
  useEffect(() => { document.title = `${title} · HearthMind`; }, [title]);
  return <>
    <header className="page-head"><h1 tabIndex={-1}>{title}</h1>{actions}</header>
    {children}
  </>;
}

export function Card({ title, children, className }: { title?: string; children: ReactNode; className?: string }) {
  const id = useId();
  return <section className={`card ${className ?? ''}`} aria-labelledby={title ? id : undefined}>
    {title && <h2 id={id}>{title}</h2>}
    {children}
  </section>;
}

export function Modal({ title, onClose, children, sheet }: { title: string; onClose: () => void; children: ReactNode; sheet?: boolean }) {
  const ref = useRef<HTMLDialogElement>(null);
  const id = useId();
  const { t } = useI18n();
  useEffect(() => {
    const d = ref.current!;
    const opener = document.activeElement as HTMLElement | null;
    d.showModal();
    return () => {
      d.close();
      // The opener may be gone (its item was deleted): keep focus in the page.
      if (opener?.isConnected) opener.focus();
      else document.getElementById('main')?.focus();
    };
  }, []);
  return <dialog ref={ref} className={sheet ? 'sheet' : ''} aria-labelledby={id}
    onCancel={(e) => { e.preventDefault(); onClose(); }}>
    <div className="dialog-head">
      <h2 id={id}>{title}</h2>
      <button type="button" className="ghost" onClick={onClose}>{t('common.close')}</button>
    </div>
    {children}
  </dialog>;
}

export function ConfirmButton({ label, message, onConfirm, danger, disabled }: {
  label: string; message: string; onConfirm: () => void; danger?: boolean; disabled?: boolean;
}) {
  const [open, setOpen] = useState(false);
  const { t } = useI18n();
  return <>
    <button type="button" className={danger ? 'danger' : ''} disabled={disabled} onClick={() => setOpen(true)}>{label}</button>
    {open && <Modal title={label} onClose={() => setOpen(false)}>
      <p>{message}</p>
      <div className="row">
        <button type="button" className={danger ? 'danger' : 'primary'} onClick={() => { setOpen(false); onConfirm(); }}>{t('common.confirm')}</button>
        <button type="button" onClick={() => setOpen(false)}>{t('common.cancel')}</button>
      </div>
    </Modal>}
  </>;
}

export function Field({ label, children }: { label: string; children: ReactNode }) {
  return <label className="field"><span>{label}</span>{children}</label>;
}

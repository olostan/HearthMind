import { useState, type FormEvent, type MouseEvent } from 'react';
import { useQuery } from '@tanstack/react-query';
import { api } from '../api/client';
import type { Point, Timeline } from '../api/types';
import { useI18n, type Key } from '../i18n';
import { clamp01 } from '../lib/format';
import { Field } from './ui';

export function rectangle(left: number, top: number, width: number, height: number): Point[] {
  const x1 = clamp01(left / 100), y1 = clamp01(top / 100), x2 = clamp01((left + width) / 100), y2 = clamp01((top + height) / 100);
  return [[x1, y1], [x2, y1], [x2, y2], [x1, y2]];
}

/** Polygons in normalized image coordinates. Pointer: click corners. Keyboard: rectangle form. */
export function MaskEditor({ cameraId, initial, onSave, saving }: { cameraId: string; initial: Point[][]; onSave: (m: Point[][]) => void; saving: boolean }) {
  const { t } = useI18n();
  const [masks, setMasks] = useState(initial);
  const [draft, setDraft] = useState<Point[]>([]);
  const latest = useQuery({ queryKey: ['timeline', 'latest', cameraId], queryFn: () => api<Timeline>(`/timeline?camera=${cameraId}&limit=1`) });
  const image = latest.data?.items[0]?.thumbnail_url;
  function place(e: MouseEvent<HTMLDivElement>) {
    const r = e.currentTarget.getBoundingClientRect();
    const p: Point = [+clamp01((e.clientX - r.left) / r.width).toFixed(4), +clamp01((e.clientY - r.top) / r.height).toFixed(4)];
    setDraft((d) => [...d, p]);
  }
  function addRect(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const f = new FormData(e.currentTarget);
    const n = (k: string) => Number(f.get(k));
    setMasks((m) => [...m, rectangle(n('left'), n('top'), n('width'), n('height'))]);
  }
  const points = (p: Point[]) => p.map(([x, y]) => `${x},${y}`).join(' ');
  return <div>
    {!image && <p className="muted">{t('privacy.masks.noImage')}</p>}
    <div className="mask-canvas" onClick={place} data-testid="mask-canvas" role="img" aria-label={t('privacy.masks.canvas')}>
      {image && <img src={image} alt="" />}
      <svg viewBox="0 0 1 1" preserveAspectRatio="none">
        {masks.map((m, i) => <polygon key={i} points={points(m)} />)}
        {draft.length > 0 && <polyline points={points(draft)} />}
      </svg>
    </div>
    <div className="row">
      <button type="button" disabled={draft.length < 3} onClick={() => { setMasks([...masks, draft]); setDraft([]); }}>{t('privacy.masks.close')}</button>
      <button type="button" disabled={draft.length === 0} onClick={() => setDraft(draft.slice(0, -1))}>{t('privacy.masks.undo')}</button>
    </div>
    <ul className="row plain">{masks.map((_, i) => <li key={i}>
      <button type="button" onClick={() => setMasks(masks.filter((_, j) => j !== i))}>{t('privacy.masks.remove', { n: i + 1 })}</button>
    </li>)}</ul>
    <form onSubmit={addRect}>
      <fieldset className="row end">
        <legend>{t('privacy.masks.rect')}</legend>
        {(['left', 'top', 'width', 'height'] as const).map((k) => <Field key={k} label={t(`privacy.masks.${k}` as Key)}>
          <input type="number" name={k} min={k === 'width' || k === 'height' ? 1 : 0} max={100} defaultValue={k === 'left' || k === 'top' ? 0 : 25} required />
        </Field>)}
        <button type="submit">{t('privacy.masks.addRect')}</button>
      </fieldset>
    </form>
    <button type="button" className="primary" disabled={saving} onClick={() => onSave(masks)}>{t('common.save')}</button>
  </div>;
}

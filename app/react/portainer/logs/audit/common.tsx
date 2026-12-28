import { PropsWithChildren, useEffect, useRef } from 'react';
import { X } from 'lucide-react';

import { Button } from '@@/buttons';

import styles from './Audit.module.css';

export function Drawer({
  title,
  children,
  onClose,
  busy = false,
}: PropsWithChildren<{ title: string; onClose(): void; busy?: boolean }>) {
  const dialog = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const element = dialog.current;
    element?.showModal();
    return () => element?.close();
  }, []);
  return (
    <dialog
      ref={dialog}
      className={styles.drawer}
      aria-label={title}
      onCancel={(e) => {
        e.preventDefault();
        if (!busy) onClose();
      }}
    >
      <div className={styles.heading}>
        <h2>{title}</h2>
        <Button
          color="none"
          icon={X}
          aria-label={`Close ${title}`}
          onClick={onClose}
          disabled={busy}
          data-cy="audit-drawer-close"
        />
      </div>
      {children}
    </dialog>
  );
}

export function Notice({
  children,
  warning = false,
}: PropsWithChildren<{ warning?: boolean }>) {
  return (
    <div
      className={warning ? styles.warning : styles.notice}
      role={warning ? 'alert' : 'status'}
    >
      {children}
    </div>
  );
}

export function Segments<T extends string>({
  label,
  options,
  value,
  onChange,
}: {
  label: string;
  options: readonly T[];
  value: T;
  onChange(next: NoInfer<T>): void;
}) {
  return (
    <div className={styles.segments} role="group" aria-label={label}>
      {options.map((option) => (
        <button
          type="button"
          key={option}
          aria-pressed={option === value}
          onClick={() => onChange(option)}
        >
          {option}
        </button>
      ))}
    </div>
  );
}

export function bytes(value?: number) {
  if (value === undefined || value < 0) return 'Unknown';
  if (value === 0) return '0 B';
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB'];
  const index = Math.max(
    0,
    Math.min(units.length - 1, Math.floor(Math.log2(value) / 10))
  );
  return `${(value / 1024 ** index).toLocaleString(undefined, { maximumFractionDigits: 1 })} ${units[index]}`;
}

export function timestamp(value?: number) {
  return value ? new Date(value * 1000).toLocaleString() : 'Unknown';
}

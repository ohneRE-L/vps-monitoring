import { useLayoutEffect, useRef, type ReactNode } from 'react';

// Native modal dialogs keep Tab inside and make the page underneath inert.
export function Dialog({ children, label, onClose, drawer = false }: {
  children: ReactNode; label: string; onClose: () => void; drawer?: boolean;
}) {
  const ref = useRef<HTMLDialogElement>(null);
  useLayoutEffect(() => {
    const opener = document.activeElement;
    const dialog = ref.current!;
    dialog.showModal();
    dialog.querySelector<HTMLElement>('input, select, [aria-current="page"]')?.focus();
    return () => {
      dialog.close();
      if (opener instanceof HTMLElement) opener.focus({ preventScroll: true });
    };
  }, []);
  return (
    <dialog
      ref={ref}
      className={drawer ? 'app-dialog drawer' : 'app-dialog'}
      aria-label={label}
      onCancel={(event) => { event.preventDefault(); onClose(); }}
      onClick={(event) => { if (event.target === ref.current && drawer) onClose(); }}
    >
      {children}
    </dialog>
  );
}

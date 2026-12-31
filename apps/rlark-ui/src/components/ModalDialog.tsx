import { useEffect, useId, useRef, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { overlayContainer } from "../utils/overlayContainer";

let scrollLocks = 0;
let previousBodyOverflow = "";

function lockScroll() {
  if (scrollLocks === 0) {
    previousBodyOverflow = document.body.style.overflow;
    document.body.style.overflow = "hidden";
  }
  scrollLocks++;
}

function unlockScroll() {
  scrollLocks = Math.max(0, scrollLocks - 1);
  if (scrollLocks === 0) document.body.style.overflow = previousBodyOverflow;
}

const focusable =
  'button:not(:disabled), input:not(:disabled), select:not(:disabled), textarea:not(:disabled), a[href], [tabindex]:not([tabindex="-1"])';

export function ModalDialog({
  title,
  pending = false,
  onClose,
  children,
  actions,
  className = "",
  backdropClassName = "",
  dismissOnBackdrop = false,
  closeLabel = "Close",
}: {
  title: string;
  pending?: boolean;
  onClose: () => void;
  children: ReactNode;
  actions?: ReactNode;
  className?: string;
  backdropClassName?: string;
  dismissOnBackdrop?: boolean;
  closeLabel?: string;
}) {
  const titleId = useId();
  const ref = useRef<HTMLElement>(null);
  const closeRef = useRef(onClose);
  const pendingRef = useRef(pending);
  closeRef.current = onClose;
  pendingRef.current = pending;

  useEffect(() => {
    const previous = document.activeElement as HTMLElement | null;
    lockScroll();
    const root = ref.current;
    const initial =
      root?.querySelector<HTMLElement>("[data-modal-initial-focus]") ?? root;
    initial?.focus();
    return () => {
      unlockScroll();
      if (previous && typeof previous.focus === "function") previous.focus();
    };
  }, []);

  const content = (
    <div
      className={`modal-backdrop job-lifecycle-backdrop ${backdropClassName}`.trim()}
      onMouseDown={
        dismissOnBackdrop
          ? (event) => {
              if (event.target === event.currentTarget && !pendingRef.current)
                closeRef.current();
            }
          : undefined
      }
    >
      <section
        ref={ref}
        tabIndex={-1}
        className={`modal enrollment-modal ${className}`.trim()}
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        onKeyDown={(event) => {
          if (event.key === "Escape") {
            event.stopPropagation();
            if (!pendingRef.current) closeRef.current();
            return;
          }
          if (event.key !== "Tab") return;
          const items = Array.from(
            ref.current?.querySelectorAll<HTMLElement>(focusable) ?? [],
          ).filter(
            (item) =>
              item.getClientRects().length > 0 &&
              !item.matches(":disabled") &&
              item.getAttribute("aria-hidden") !== "true",
          );
          if (!items.length) {
            event.preventDefault();
            ref.current?.focus();
            return;
          }
          const first = items[0];
          const last = items[items.length - 1];
          if (
            event.shiftKey &&
            (document.activeElement === first ||
              document.activeElement === ref.current)
          ) {
            event.preventDefault();
            last.focus();
          } else if (
            !event.shiftKey &&
            (document.activeElement === last ||
              document.activeElement === ref.current)
          ) {
            event.preventDefault();
            first.focus();
          }
        }}
      >
        <div className="job-lifecycle-head">
          <h2 id={titleId}>{title}</h2>
          <button
            className="icon-button"
            type="button"
            disabled={pending}
            onClick={() => closeRef.current()}
            aria-label={closeLabel}
          >
            ×
          </button>
        </div>
        <div className="job-lifecycle-body">{children}</div>
        {actions && <div className="job-lifecycle-actions">{actions}</div>}
      </section>
    </div>
  );
  return createPortal(content, overlayContainer());
}

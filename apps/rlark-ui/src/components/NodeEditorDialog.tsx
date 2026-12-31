import { useEffect, type ReactNode } from "react";
import { ENROLLMENT_LEAVE } from "../utils/enrollmentNavigation";
import { ModalDialog } from "./ModalDialog";

export function NodeEditorDialog({
  title,
  pending,
  dirty,
  onClose,
  children,
  actions,
  closeLabel,
}: {
  title: string;
  pending: boolean;
  dirty: boolean;
  onClose: () => void;
  children: ReactNode;
  actions: ReactNode;
  closeLabel?: string;
}) {
  useEffect(() => {
    const leave = (event: Event) => {
      if (pending || dirty) event.preventDefault();
    };
    const unload = (event: BeforeUnloadEvent) => {
      if (pending || dirty) {
        event.preventDefault();
        event.returnValue = "";
      }
    };
    window.addEventListener(ENROLLMENT_LEAVE, leave);
    window.addEventListener("beforeunload", unload);
    return () => {
      window.removeEventListener(ENROLLMENT_LEAVE, leave);
      window.removeEventListener("beforeunload", unload);
    };
  }, [dirty, pending]);
  return (
    <ModalDialog
      title={title}
      pending={pending}
      onClose={onClose}
      actions={actions}
      closeLabel={closeLabel}
    >
      {children}
    </ModalDialog>
  );
}

import { useCallback, useState } from "react";
import { enrollmentCopy } from "../i18n/enrollment";
import { ModalDialog } from "./ModalDialog";

export interface ConfirmOptions {
  title?: string;
  message: string;
  confirmLabel?: string;
  cancelLabel?: string;
  danger?: boolean;
}

export function ConfirmDialog({
  zh,
  options,
  onResolve,
}: {
  zh: boolean;
  options: ConfirmOptions;
  onResolve: (confirmed: boolean) => void;
}) {
  const copy = enrollmentCopy(zh).confirm;
  return (
    <ModalDialog
      title={options.title ?? copy.title}
      onClose={() => onResolve(false)}
      closeLabel={zh ? "关闭" : "Close"}
      className="confirm-dialog"
      backdropClassName="confirm-dialog-backdrop"
      dismissOnBackdrop
      actions={
        <>
          <button
            className="secondary-button"
            type="button"
            data-modal-initial-focus
            onClick={() => onResolve(false)}
          >
            {options.cancelLabel ?? copy.cancel}
          </button>
          <button
            className={`primary-button${options.danger ? " danger" : ""}`}
            type="button"
            onClick={() => onResolve(true)}
          >
            {options.confirmLabel ?? copy.confirm}
          </button>
        </>
      }
    >
      <p>{options.message}</p>
    </ModalDialog>
  );
}

export function useConfirm(zh: boolean) {
  const [request, setRequest] = useState<{
    options: ConfirmOptions;
    resolve: (confirmed: boolean) => void;
  }>();
  const confirm = useCallback(
    (options: ConfirmOptions | string) =>
      new Promise<boolean>((resolve) => {
        const resolved =
          typeof options === "string" ? { message: options } : options;
        setRequest({ options: resolved, resolve });
      }),
    [],
  );
  const confirmDialog = request ? (
    <ConfirmDialog
      zh={zh}
      options={request.options}
      onResolve={(confirmed) => {
        request.resolve(confirmed);
        setRequest(undefined);
      }}
    />
  ) : null;
  return { confirm, confirmDialog };
}

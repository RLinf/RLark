import { useState } from "react";
import { Copy, Eye, EyeOff } from "lucide-react";
import { enrollmentCopy } from "../i18n/enrollment";
import { copyText } from "../utils/clipboard";

// No storage, URL or download path. Unmounting discards delivery state.
export function SensitiveText({
  title,
  text,
  zh,
}: {
  title: string;
  text: string;
  zh: boolean;
}) {
  const [visible, setVisible] = useState(false);
  const [feedback, setFeedback] = useState("");
  const copy = enrollmentCopy(zh).sensitive;
  return (
    <section className="enrollment-text">
      <div className="enrollment-text-head">
        <strong>{title}</strong>
        <button
          className="secondary-button"
          type="button"
          aria-pressed={visible}
          onClick={() => setVisible(!visible)}
        >
          {visible ? <EyeOff size={14} /> : <Eye size={14} />}
          {visible ? copy.hide : copy.reveal}
        </button>
        <button
          className="secondary-button"
          type="button"
          aria-label={copy.copyRaw}
          title={visible ? copy.copyRaw : copy.copyHiddenTitle}
          onClick={async () => {
            const ok = await copyText(text);
            setFeedback(
              ok
                ? copy.copied
                : visible
                  ? copy.copyFailedVisible
                  : copy.copyFailedHidden,
            );
          }}
        >
          <Copy size={14} />
          {copy.copyRaw}
        </button>
      </div>
      <pre>{visible ? text : copy.hiddenPlaceholder}</pre>
      <span role="status" aria-live="polite">
        {feedback}
      </span>
    </section>
  );
}

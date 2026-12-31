import { useEffect, useState } from "react";
import { Copy } from "lucide-react";
import type { NodeServiceCertificate } from "../backend";
import { enrollmentCopy } from "../i18n/enrollment";
import { copyText } from "../utils/clipboard";
import {
  buildDockerNodeAgentConfig,
  buildDockerNodeCompose,
  buildDockerNodeSetupCommands,
  DEFAULT_DOCKER_AGENT_IMAGE,
} from "../utils/dockerDeployment";

function DeploymentBlock({
  title,
  text,
  zh,
}: {
  title: string;
  text: string;
  zh: boolean;
}) {
  const copy = enrollmentCopy(zh).docker;
  const [feedback, setFeedback] = useState("");
  useEffect(() => setFeedback(""), [text]);
  return (
    <section className="docker-deployment-block">
      <div className="docker-deployment-block-head">
        <strong>{title}</strong>
        <button
          type="button"
          className="secondary-button"
          onClick={async () => {
            const ok = await copyText(text);
            setFeedback(ok ? copy.copied : copy.copyFailed);
          }}
        >
          <Copy size={14} />
          {copy.copy}
        </button>
      </div>
      <pre>{text}</pre>
      <span role="status" aria-live="polite">
        {feedback}
      </span>
    </section>
  );
}

export function DockerNodeDeployment({
  credential,
  zh,
}: {
  credential: NodeServiceCertificate;
  zh: boolean;
}) {
  const copy = enrollmentCopy(zh).docker;
  const [image, setImage] = useState(DEFAULT_DOCKER_AGENT_IMAGE);
  const [enableDockerProbe, setEnableDockerProbe] = useState(false);
  const agentConfig = buildDockerNodeAgentConfig(credential, {
    enableDockerProbe,
  });
  const compose = buildDockerNodeCompose({ image, enableDockerProbe });
  const commands = buildDockerNodeSetupCommands(zh);
  return (
    <section className="docker-deployment-panel">
      <div className="docker-deployment-head">
        <h4>{copy.title}</h4>
        <p>{copy.intro}</p>
      </div>
      <label className="docker-deployment-field">
        {copy.imageLabel}
        <input
          aria-label={copy.imageLabel}
          value={image}
          onChange={(event) => setImage(event.target.value)}
        />
      </label>
      <label className="enrollment-ack">
        <input
          type="checkbox"
          checked={enableDockerProbe}
          onChange={(event) => setEnableDockerProbe(event.target.checked)}
        />
        {copy.probeLabel}
      </label>
      {enableDockerProbe && (
        <p className="docker-deployment-warning" role="note">
          {copy.probeWarning}
        </p>
      )}
      <p className="muted">{copy.certHint}</p>
      <DeploymentBlock title={copy.agentTitle} text={agentConfig} zh={zh} />
      <DeploymentBlock title={copy.composeTitle} text={compose} zh={zh} />
      <DeploymentBlock title={copy.commandsTitle} text={commands} zh={zh} />
    </section>
  );
}

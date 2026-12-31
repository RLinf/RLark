// Typed copy for enrollment and node-management surfaces. Keep user-visible
// wording in one place, including the explicit secret-copy warning and the
// confirmation defaults shared by all enrollment dialogs.
export interface EnrollmentCopy {
  confirm: { title: string; cancel: string; confirm: string };
  sensitive: {
    reveal: string;
    hide: string;
    copyRaw: string;
    copyHiddenTitle: string;
    copied: string;
    copyFailedVisible: string;
    copyFailedHidden: string;
    hiddenPlaceholder: string;
  };
  docker: {
    title: string;
    intro: string;
    imageLabel: string;
    probeLabel: string;
    probeWarning: string;
    certHint: string;
    copy: string;
    copied: string;
    copyFailed: string;
    composeTitle: string;
    agentTitle: string;
    commandsTitle: string;
  };
}

export function enrollmentCopy(zh: boolean): EnrollmentCopy {
  return zh
    ? {
        confirm: { title: "请确认", cancel: "取消", confirm: "确认" },
        sensitive: {
          reveal: "显示",
          hide: "隐藏",
          copyRaw: "复制原文（含秘密）",
          copyHiddenTitle: "复制实际原文（含秘密），不是隐藏占位文本",
          copied: "已复制原文（含秘密），请妥善保管",
          copyFailedVisible: "复制失败，请手动选择上方原文复制",
          copyFailedHidden: "复制失败，请先点击“显示”查看原文后手动复制",
          hiddenPlaceholder: "敏感内容已隐藏",
        },
        docker: {
          title: "Docker 部署样例",
          intro:
            "在目标 Linux Docker 主机上用 Compose 运行节点管理 Agent。该示例不启用任务执行，也不提供远程安装；容器重启策略由 Docker 管理。",
          imageLabel: "Agent 镜像",
          probeLabel: "启用只读 Docker 版本探针（挂载 Docker socket）",
          probeWarning:
            "挂载 Docker socket 等同于授予宿主机 Docker 控制能力，即使当前仅执行版本探针。仅应在可信环境或隔离实验中启用。",
          certHint:
            "先将上方 ca.crt、node.crt、node.key 保存到 /opt/rlark/agent-node/certs/，并保存下面两个配置文件。",
          copy: "复制",
          copied: "已复制",
          copyFailed: "复制失败，请手动选择复制",
          composeTitle: "compose.yaml",
          agentTitle: "agent.yaml",
          commandsTitle: "目标主机操作步骤",
        },
      }
    : {
        confirm: { title: "Confirm", cancel: "Cancel", confirm: "Confirm" },
        sensitive: {
          reveal: "Reveal",
          hide: "Hide",
          copyRaw: "Copy raw text (contains secret)",
          copyHiddenTitle:
            "Copies the actual raw text (contains secret), not the hidden placeholder",
          copied: "Copied raw text (contains secret); keep it secure",
          copyFailedVisible:
            "Copy failed; manually select and copy the text above",
          copyFailedHidden:
            "Copy failed; choose Reveal and copy the raw text manually",
          hiddenPlaceholder: "Sensitive content hidden",
        },
        docker: {
          title: "Docker deployment sample",
          intro:
            "Run the node-management Agent with Compose on a Linux Docker host. This example does not enable execution or remote installation. Docker manages container restart.",
          imageLabel: "Agent image",
          probeLabel:
            "Enable read-only Docker version probe (mount Docker socket)",
          probeWarning:
            "Mounting the Docker socket grants host Docker control capability even though the Agent currently performs only a version probe. Enable it only in trusted environments or isolated experiments.",
          certHint:
            "First save ca.crt, node.crt and node.key above into /opt/rlark/agent-node/certs/, then save the two configuration files below.",
          copy: "Copy",
          copied: "Copied",
          copyFailed: "Copy failed; select and copy manually",
          composeTitle: "compose.yaml",
          agentTitle: "agent.yaml",
          commandsTitle: "Target host steps",
        },
      };
}

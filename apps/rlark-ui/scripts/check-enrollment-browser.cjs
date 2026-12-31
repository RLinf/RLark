// Run after npm run build. Route interception serves the production bundle;
// no HTTP server or background development process is started.
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || "playwright");
const assert = require("node:assert/strict");
const fs = require("node:fs/promises");
const path = require("node:path");

(async () => {
  const browser = await chromium.launch({ args: ["--no-sandbox"] });
  try {
    const page = await browser.newPage({
      viewport: { width: 1440, height: 1000 },
    });
    const errors = [];
    const captures = [];
    const capture = async (name) => {
      if (!process.env.SCREENSHOT_DIR) return;
      await fs.mkdir(process.env.SCREENSHOT_DIR, { recursive: true });
      await page.evaluate(() => document.fonts.ready);
      const file = `${name}.png`;
      await page.screenshot({
        path: path.join(process.env.SCREENSHOT_DIR, file),
        animations: "disabled",
      });
      captures.push({
        name,
        file,
        url: page.url(),
        viewport: page.viewportSize(),
        source: "Working-tree production bundle with API fixtures",
      });
    };
    page.on("pageerror", (error) => errors.push(error.message));
    await page.addInitScript(() => {
      sessionStorage.setItem("rlark-auth-token", "browser-test");
      const admin = location.pathname.startsWith("/admin");
      sessionStorage.setItem("rlark-auth-role", admin ? "admin" : "user");
      if (admin) sessionStorage.setItem("rlark-admin-auth", "1");
      else sessionStorage.removeItem("rlark-admin-auth");
    });
    const scope = {
      id: "rlark-lab",
      clientId: "lab",
      name: "rlark-lab",
      uid: "scope-uid",
      tenantId: "default",
      agentNamespace: "rlark-lab",
      managementMode: "NodeOnly",
      totalNodes: 0,
      onlineNodes: 0,
      connectedNodes: 0,
      accessReason: "NoNodesRegistered",
      phase: "Offline",
    };
    let created = false,
      signingCalls = 0,
      signFailureMode = "rejected";
    const node = {
      apiVersion: "rlinf.io/v1alpha1",
      kind: "Node",
      metadata: {
        name: "node-a",
        namespace: "rlark-lab",
        uid: "node-uid",
        resourceVersion: "1",
        generation: 2,
        annotations: {},
        labels: {},
      },
      spec: { identity: { id: "machine-a" }, runtime: { type: "Raw" } },
      status: {
        observedNodeLabels: {
          "rlark.io/city": "legacy-city",
          "example.com/external": "observed",
          "example.com/recheck": "before",
        },
        observedNodeAnnotations: {},
        nodeLabelsStatus: {
          observedGeneration: 2,
          desiredRevision: "stale",
          state: "Failed",
          reason: "OwnershipConflict",
          message: "conflict details",
          observedAt: "2026-12-17T04:00:00Z",
        },
        nodeAnnotationsStatus: {
          observedGeneration: 2,
          desiredRevision:
            "44136fa355b3678a1146ad16f7e8649e94fb4fc21fe77e8310c060f61caaff8a",
          appliedRevision:
            "44136fa355b3678a1146ad16f7e8649e94fb4fc21fe77e8310c060f61caaff8a",
          state: "Applied",
          reason: "Applied",
          observedAt: "2026-12-17T04:05:00Z",
        },
      },
    };
    let nodeMode = false;
    const nodeB = structuredClone(node);
    Object.assign(nodeB.metadata, { name: "node-b", uid: "node-b-uid" });
    nodeB.spec.identity.id = "machine-b";
    let batchFailure = true;
    let failRecheckOnce = false;
    let applyThenFailRecheckOnce = false;
    let failNodeList = false;
    let failClusterReads = false;
    let metadataWrites = 0;
    let credentialListFailure = false;
    let allowRevoke = false;
    let credentialReadGate;
    const batchWrites = [];
    await page.route("http://enrollment.test/**", async (route) => {
      const request = route.request();
      const pathname = new URL(request.url()).pathname;
      const json = (body, status = 200) =>
        route.fulfill({ json: body, status });
      if (pathname.startsWith("/api/")) {
        if (pathname === "/api/v1/users/me")
          return json({
            username: "fixture-user",
            role: "user",
            defaultTenantId: "default",
            tenantIDs: ["default"],
            tenants: [{ id: "default", name: "default", role: "member" }],
          });
        if (
          pathname === `/api/v1/certificates/access/${"a".repeat(64)}/revoke` &&
          request.method() === "POST"
        ) {
          credentialListFailure = true;
          return json({ ok: true });
        }
        if (
          pathname === "/api/v1/certificates/access" &&
          request.method() === "GET"
        ) {
          if (credentialReadGate) await credentialReadGate;
          return credentialListFailure
            ? json({ message: "credential list unavailable" }, 503)
            : json({
                can_revoke: allowRevoke,
                continue: "",
                items: [
                  {
                    ...Object.fromEntries(new URL(request.url()).searchParams),
                    cluster_id: "lab",
                    id: "a".repeat(64),
                    serial_number: "123",
                    status: "unknown",
                    ...(scope.managementMode === "ClusterAgent"
                      ? { profile: "agent", material: true }
                      : {
                          profile: "node-service",
                          node_id: "fixture-node",
                          runtime: "Docker",
                        }),
                    issued_at: "2026-12-01T08:00:00Z",
                    expires_at: "2027-12-01T08:00:00Z",
                  },
                ],
              });
        }
        if (pathname === "/api/v1/certificates/agent/lab")
          return json({
            cluster_id: "lab",
            ca_cert: "TEST-CA",
            agent_cert: "TEST-CERT",
            agent_key: "TEST-PRIVATE-KEY",
            server_addr: "https://server.example:8443",
          });
        if (pathname === "/api/v1/rlinf.io/v1alpha1/nodes")
          return failNodeList
            ? json({ message: "refresh unavailable" }, 503)
            : json({ items: nodeMode ? [node, nodeB] : [] });
        const uncordonMatch = pathname.match(
          /\/api\/v1\/rlinf\.io\/v1alpha1\/nodes\/(node-[ab])\/uncordon$/,
        );
        if (uncordonMatch && request.method() === "POST") {
          const target = uncordonMatch[1] === "node-b" ? nodeB : node;
          target.spec.unschedulable = false;
          return json({ success: true, data: target });
        }
        if (
          pathname === "/api/v1/rlinf.io/v1alpha1/nodes/node-a" ||
          pathname === "/api/v1/rlinf.io/v1alpha1/nodes/node-b"
        ) {
          const target = pathname.endsWith("node-b") ? nodeB : node;
          if (request.method() === "PATCH") {
            metadataWrites++;
            const patch = request.postDataJSON();
            if (patch.metadata?.uid)
              assert.equal(patch.metadata.uid, target.metadata.uid);
            const failAfterApply =
              patch.spec?.nodeLabels?.["example.com/external"] === "applied" &&
              applyThenFailRecheckOnce;
            if (failAfterApply) applyThenFailRecheckOnce = false;
            if (
              patch.metadata?.annotations?.["rlark.io/city"] === "batch-city"
            ) {
              batchWrites.push(target.metadata.name);
              if (target === nodeB && batchFailure)
                return json({ message: "temporary write failure" }, 503);
            }
            if (
              patch.spec?.nodeLabels?.["example.com/recheck"] === "after" &&
              failRecheckOnce
            ) {
              failRecheckOnce = false;
              return json({ message: "temporary write timeout" }, 503);
            }
            if (patch.metadata?.annotations)
              for (const [key, value] of Object.entries(
                patch.metadata.annotations,
              )) {
                if (value === null) delete target.metadata.annotations[key];
                else target.metadata.annotations[key] = value;
              }
            if (patch.spec)
              for (const [field, value] of Object.entries(patch.spec)) {
                if (
                  value !== null &&
                  typeof value === "object" &&
                  !Array.isArray(value)
                ) {
                  target.spec[field] ||= {};
                  for (const [key, nestedValue] of Object.entries(value)) {
                    if (nestedValue === null) delete target.spec[field][key];
                    else target.spec[field][key] = nestedValue;
                  }
                } else if (value === null) {
                  delete target.spec[field];
                } else {
                  target.spec[field] = value;
                }
              }
            if (failAfterApply)
              return json({ message: "write response lost after apply" }, 503);
          }
          return json(target);
        }
        if (pathname === "/api/v1/system-config")
          return json({ deployment: {} });
        if (pathname === "/api/v1/clusters" && request.method() === "POST") {
          assert.deepEqual(request.postDataJSON(), {
            cluster_id: "lab",
            tenant_id: "default",
            management_mode: "NodeOnly",
          });
          created = true;
          return json({ data: scope }, 201);
        }
        if (pathname === "/api/v1/clusters") {
          if (failClusterReads)
            return json({ message: "cluster list unavailable" }, 503);
          return json({ data: created ? [scope] : [] });
        }
        if (pathname === "/api/v1/clusters/rlark-lab") {
          if (failClusterReads)
            return json({ message: "cluster detail unavailable" }, 503);
          return json({ data: scope });
        }
        if (pathname === "/api/v1/certificates/node-service") {
          signingCalls++;
          const identity = request.postDataJSON();
          assert.deepEqual(identity, {
            cluster_id: "lab",
            cluster_uid: "scope-uid",
            tenant_id: "default",
            node_id: "machine-a",
            runtime: "Docker",
          });
          if (signFailureMode === "rejected")
            return json(
              {
                message: "node identity rejected",
                details: { signingResult: "Rejected" },
              },
              400,
            );
          if (signFailureMode === "unconfirmed")
            return json(
              {
                message: "signing result unconfirmed",
                details: { signingResult: "Unconfirmed" },
              },
              502,
            );
          return json({
            ...identity,
            ca_cert: "TEST-CA",
            node_cert: "TEST-CERT",
            node_key: "TEST-PRIVATE-KEY",
            server_addr: "https://server.example:8443",
            serial_number: "test-serial",
          });
        }
        return json({ items: [], data: [] });
      }
      const filename =
        pathname.startsWith("/assets/") || /\.(png|svg|geojson)$/.test(pathname)
          ? path.resolve("dist", `.${pathname}`)
          : path.resolve("dist/index.html");
      const contentType = filename.endsWith(".js")
        ? "application/javascript"
        : filename.endsWith(".css")
          ? "text/css"
          : filename.endsWith(".png")
            ? "image/png"
            : filename.endsWith(".svg")
              ? "image/svg+xml"
              : "text/html";
      return route.fulfill({ body: await fs.readFile(filename), contentType });
    });
    await page.goto("http://enrollment.test/admin/create-cluster");
    await page.getByLabel("接入方式").selectOption("NodeOnly");
    await page.getByLabel("集群 ID").fill("lab");
    assert.equal(
      await page
        .locator(".sidebar nav")
        .getByRole("button", { name: "创建集群", exact: true })
        .count(),
      0,
    );
    await capture("01-cluster-creation-dialog");
    await page
      .getByRole("dialog", { name: "创建集群", exact: true })
      .getByRole("button", { name: "创建集群", exact: true })
      .click();
    await page.getByText("集群已创建，暂无节点").waitFor();
    await capture("02-empty-cluster-created");
    await page.getByRole("button", { name: "查看集群", exact: true }).click();
    await page.getByRole("tab", { name: "节点资源", exact: true }).click();
    assert.equal(await page.getByRole("tabpanel").count(), 1);
    await page.getByRole("tab", { name: "接入管理", exact: true }).click();
    await page.getByText("fixture-node", { exact: true }).waitFor();
    assert.equal(await page.getByLabel("搜索接入凭据").isDisabled(), false);
    assert.equal(
      await page
        .getByRole("button", { name: "吊销", exact: true })
        .isDisabled(),
      true,
    );
    await capture("03-node-service-credential-table");
    allowRevoke = true;
    const refreshList = page.getByRole("button", {
      name: "刷新列表",
      exact: true,
    });
    await refreshList.click();
    await page.getByRole("button", { name: "吊销", exact: true }).click();
    await page.locator(".confirm-dialog .primary-button").click();
    await page.getByText(/吊销成功，但列表刷新失败/).waitFor();
    await page.locator("tbody").getByText("已吊销", { exact: true }).waitFor();
    credentialListFailure = false;
    await refreshList.click();
    await page.getByText(/吊销状态查询暂时不可用/).waitFor();
    await page.locator("tbody").getByText("已吊销", { exact: true }).waitFor();
    assert.equal(
      await page
        .getByRole("button", { name: "吊销", exact: true })
        .isDisabled(),
      true,
    );
    allowRevoke = false;
    await page
      .getByText(/吊销成功，但列表刷新失败/)
      .waitFor({ state: "hidden" });
    await page
      .getByRole("button", { name: "添加接入凭据", exact: true })
      .click();
    let dialog = page.getByRole("dialog", {
      name: "节点接入凭据",
      exact: true,
    });
    await dialog
      .getByLabel("稳定 Node ID（不是主机名或 IP）")
      .fill("machine-a");
    await dialog.getByRole("checkbox").check();
    await dialog.getByRole("button", { name: "签发凭据", exact: true }).click();
    await dialog
      .getByText("Server 明确拒绝，未签发", { exact: false })
      .waitFor();
    await capture("04-credential-issuance-error");
    assert.equal(signingCalls, 1);
    signFailureMode = "unconfirmed";
    await dialog.getByRole("button", { name: "签发凭据", exact: true }).click();
    await dialog
      .getByText("签发结果不确定，可能已签发", { exact: false })
      .waitFor();
    assert.equal(signingCalls, 2);
    assert.equal(
      await dialog
        .getByRole("button", { name: "签发凭据", exact: true })
        .isDisabled(),
      true,
    );
    signFailureMode = "success";
    await dialog.getByRole("checkbox").check();
    await dialog.getByRole("button", { name: "签发凭据", exact: true }).click();
    await dialog
      .getByText("已签发，尚未确认节点连接", { exact: false })
      .waitFor();
    assert.equal(signingCalls, 3);
    assert.equal(
      await dialog.getByText("TEST-PRIVATE-KEY", { exact: true }).count(),
      0,
    );
    await dialog.getByText("Docker 部署样例", { exact: true }).waitFor();
    const dockerPanel = dialog.locator(".docker-deployment-panel");
    assert.match(await dockerPanel.innerText(), /docker compose up -d/);
    assert.doesNotMatch(await dockerPanel.innerText(), /systemd|systemctl/);
    const probeToggle = dialog.getByLabel(
      "启用只读 Docker 版本探针（挂载 Docker socket）",
    );
    await probeToggle.check();
    assert.match(
      await dockerPanel.innerText(),
      /\/var\/run\/docker\.sock:\/var\/run\/docker\.sock:ro/,
    );
    assert.match(
      await dockerPanel.innerText(),
      /挂载 Docker socket 等同于授予宿主机 Docker 控制能力/,
    );
    await probeToggle.uncheck();
    await capture("05-masked-credential-delivery");
    failClusterReads = true;
    const failedClusterList = page.waitForResponse(
      (response) =>
        new URL(response.url()).pathname === "/api/v1/clusters" &&
        response.request().method() === "GET" &&
        response.status() === 503,
    );
    const failedClusterDetail = page.waitForResponse(
      (response) =>
        new URL(response.url()).pathname === "/api/v1/clusters/rlark-lab" &&
        response.status() === 503,
    );
    await page.evaluate(() =>
      document.dispatchEvent(new Event("visibilitychange")),
    );
    await Promise.all([failedClusterList, failedClusterDetail]);
    await dialog
      .getByText("已签发，尚未确认节点连接", { exact: false })
      .waitFor();
    assert.equal(await dialog.count(), 1);
    failClusterReads = false;
    const key = dialog
      .locator(".enrollment-text")
      .filter({ hasText: "node.key" });
    await key.getByRole("button", { name: "显示", exact: true }).click();
    await key.getByText("TEST-PRIVATE-KEY", { exact: true }).waitFor();
    await key.getByRole("button", { name: "隐藏", exact: true }).click();
    assert.equal(
      await dialog.getByText("TEST-PRIVATE-KEY", { exact: true }).count(),
      0,
    );
    await dialog
      .getByRole("button", { name: "关闭", exact: true })
      .last()
      .click();
    let confirmDialog = page.getByRole("dialog", {
      name: "请确认",
      exact: true,
    });
    await confirmDialog
      .getByRole("button", { name: "取消", exact: true })
      .click();
    assert.equal(await dialog.count(), 1);
    await dialog
      .getByRole("button", { name: "关闭", exact: true })
      .last()
      .click();
    confirmDialog = page.getByRole("dialog", { name: "请确认", exact: true });
    await confirmDialog
      .getByRole("button", { name: "关闭并放弃", exact: true })
      .click();
    await page
      .getByRole("button", { name: "添加接入凭据", exact: true })
      .click();
    dialog = page.getByRole("dialog", { name: "节点接入凭据", exact: true });
    assert.equal(await dialog.locator(".enrollment-text").count(), 0);
    assert.equal(
      await dialog.getByLabel("稳定 Node ID（不是主机名或 IP）").inputValue(),
      "",
    );
    await page.keyboard.press("Escape");
    assert.equal(await dialog.count(), 0);
    nodeMode = true;
    await page.goto("http://enrollment.test/admin/clusters-nodes");
    await page
      .getByRole("button", { name: "查看节点 node-a", exact: true })
      .click();
    assert.match(page.url(), /rlark-lab%2Fnode-a$/);
    await capture("06-node-overview");
    await page.getByRole("button", { name: "暂停调度", exact: true }).click();
    confirmDialog = page.getByRole("dialog", { name: "请确认", exact: true });
    await confirmDialog.waitFor();
    await capture("06b-node-scheduling-confirm");
    await confirmDialog
      .getByRole("button", { name: "确认", exact: true })
      .click();
    await page.getByRole("button", { name: "恢复调度", exact: true }).waitFor();
    assert.equal(node.spec.unschedulable, true);
    await page.getByRole("button", { name: "恢复调度", exact: true }).click();
    confirmDialog = page.getByRole("dialog", { name: "请确认", exact: true });
    await confirmDialog
      .getByRole("button", { name: "确认", exact: true })
      .click();
    await page.getByRole("button", { name: "暂停调度", exact: true }).waitFor();
    assert.equal(node.spec.unschedulable, false);
    await page.getByRole("tab", { name: "管理属性", exact: true }).click();
    await capture("07-node-management-properties");
    await page
      .getByRole("button", { name: "编辑管理属性", exact: true })
      .click();
    dialog = page.getByRole("dialog", { name: "编辑管理属性", exact: true });
    const categoryLayout = await dialog
      .locator("fieldset .enrollment-ack")
      .first()
      .evaluate((label) => {
        const input = label.querySelector("input");
        const style = getComputedStyle(label);
        const inputStyle = getComputedStyle(input);
        return {
          direction: style.flexDirection,
          width: input.getBoundingClientRect().width,
          padding: inputStyle.paddingTop,
        };
      });
    assert.equal(categoryLayout.direction, "row");
    assert.ok(categoryLayout.width <= 20);
    assert.equal(categoryLayout.padding, "0px");
    await dialog.getByLabel("物理位置", { exact: true }).fill("");
    await capture("08-management-property-editor");
    await page.evaluate(() => history.back());
    await page.waitForURL(/rlark-lab%2Fnode-a$/);
    assert.equal(await dialog.count(), 1);
    assert.equal(
      await dialog.getByLabel("物理位置", { exact: true }).inputValue(),
      "",
    );
    await page
      .getByRole("tab", { name: "概览", exact: true })
      .click({ force: true });
    assert.equal(await dialog.count(), 1);
    await dialog.getByRole("button", { name: "保存", exact: true }).click();
    await dialog.waitFor({ state: "hidden" });
    assert.equal(node.metadata.annotations["rlark.io/city"], "");
    assert.equal(
      node.status.observedNodeLabels["rlark.io/city"],
      "legacy-city",
    );
    await page
      .getByRole("button", { name: "编辑管理属性", exact: true })
      .click();
    dialog = page.getByRole("dialog", { name: "编辑管理属性", exact: true });
    await dialog
      .locator(".management-property-field")
      .filter({ hasText: "物理位置" })
      .getByRole("button", { name: "移除覆盖值", exact: true })
      .click();
    confirmDialog = page.getByRole("dialog", { name: "请确认", exact: true });
    await confirmDialog
      .getByRole("button", { name: "移除覆盖值", exact: true })
      .click();
    await dialog.getByRole("button", { name: "保存", exact: true }).click();
    await dialog.waitFor({ state: "hidden" });
    assert.equal(node.metadata.annotations["rlark.io/city"], undefined);
    assert.match(
      await page.locator(".node-property-facts").innerText(),
      /legacy-city/,
    );
    await page.getByRole("tab", { name: "数据面元数据", exact: true }).click();
    const labelFeedback = page
      .locator(".metadata-feedback")
      .filter({ hasText: "标签反馈" });
    const annotationFeedback = page
      .locator(".metadata-feedback")
      .filter({ hasText: "注解反馈" });
    assert.match(await labelFeedback.innerText(), /过期\/未确认/);
    assert.match(await labelFeedback.innerText(), /对应当前期望|revision/);
    assert.match(await annotationFeedback.innerText(), /当前/);
    assert.match(await annotationFeedback.innerText(), /已应用/);
    assert.equal(
      await page
        .getByRole("button", { name: "单次编辑", exact: true })
        .first()
        .isDisabled(),
      true,
    );
    const row = page
      .getByRole("row")
      .filter({ hasText: "example.com/external" });
    await capture("09-node-service-metadata-disabled-operations");
    await row
      .getByRole("button", { name: "转为持续维护", exact: true })
      .click();
    dialog = page.getByRole("dialog", {
      name: "编辑数据面元数据",
      exact: true,
    });
    await dialog.getByLabel("值（空字符串保留键）").fill("desired");
    await capture("10-metadata-maintenance-editor");
    await dialog.getByRole("button", { name: "确认提交", exact: true }).click();
    await dialog.waitFor({ state: "hidden" });
    assert.equal(node.spec.nodeLabels["example.com/external"], "desired");
    assert.equal(
      node.status.observedNodeLabels["example.com/external"],
      "observed",
    );
    const recheckRow = page
      .getByRole("row")
      .filter({ hasText: "example.com/recheck" });
    await recheckRow
      .getByRole("button", { name: "转为持续维护", exact: true })
      .click();
    dialog = page.getByRole("dialog", {
      name: "编辑数据面元数据",
      exact: true,
    });
    await dialog.getByLabel("值（空字符串保留键）").fill("after");
    failRecheckOnce = true;
    await dialog.getByRole("button", { name: "确认提交", exact: true }).click();
    await dialog.getByText("写入结果不确定", { exact: false }).waitFor();
    assert.equal(
      await dialog
        .getByRole("button", { name: "需先重新读取核对", exact: true })
        .isDisabled(),
      true,
    );
    assert.equal(node.spec.nodeLabels["example.com/recheck"], undefined);
    await dialog
      .getByRole("button", { name: "重新读取并核对", exact: true })
      .click();
    await dialog
      .getByRole("button", { name: "确认提交", exact: true })
      .waitFor();
    assert.equal(
      await dialog
        .getByRole("button", { name: "确认提交", exact: true })
        .isDisabled(),
      false,
    );
    await dialog.getByRole("button", { name: "确认提交", exact: true }).click();
    await dialog.waitFor({ state: "hidden" });
    assert.equal(node.spec.nodeLabels["example.com/recheck"], "after");
    const appliedRow = page
      .getByRole("row")
      .filter({ hasText: "example.com/external" });
    await appliedRow
      .getByRole("button", { name: "编辑维护值", exact: true })
      .click();
    dialog = page.getByRole("dialog", {
      name: "编辑数据面元数据",
      exact: true,
    });
    await dialog.getByLabel("值（空字符串保留键）").fill("applied");
    applyThenFailRecheckOnce = true;
    await dialog.getByRole("button", { name: "确认提交", exact: true }).click();
    await dialog.getByText("写入结果不确定", { exact: false }).waitFor();
    assert.equal(node.spec.nodeLabels["example.com/external"], "applied");
    await dialog
      .getByRole("button", { name: "重新读取并核对", exact: true })
      .click();
    await dialog.waitFor({ state: "hidden" });
    assert.equal(node.spec.nodeLabels["example.com/external"], "applied");
    await page.getByRole("tab", { name: "管理属性", exact: true }).click();
    await page
      .getByRole("button", { name: "编辑管理属性", exact: true })
      .click();
    dialog = page.getByRole("dialog", { name: "编辑管理属性", exact: true });
    await dialog.getByLabel("物理位置", { exact: true }).fill("draft-city");
    const beforeConflict = metadataWrites;
    node.metadata.annotations["rlark.io/city"] = "concurrent-city";
    await dialog.getByRole("button", { name: "保存", exact: true }).click();
    await dialog
      .getByRole("alert")
      .filter({ hasText: "管理属性已被其他操作修改" })
      .waitFor();
    assert.equal(metadataWrites, beforeConflict);
    node.metadata.uid = "replacement-uid";
    await dialog.getByRole("button", { name: "保存", exact: true }).click();
    await dialog
      .getByRole("alert")
      .filter({ hasText: "Node instance changed" })
      .waitFor();
    assert.equal(metadataWrites, beforeConflict);
    node.metadata.uid = "node-uid";
    failNodeList = true;
    const failedRefresh = page.waitForResponse(
      (response) =>
        response.url().includes("/nodes") && response.status() === 503,
    );
    await failedRefresh; // The normal periodic refresh runs without a development server.
    assert.equal(await dialog.count(), 1);
    assert.equal(
      await dialog.getByLabel("物理位置", { exact: true }).inputValue(),
      "draft-city",
    );
    failNodeList = false;
    await dialog.getByRole("button", { name: "取消", exact: true }).click();
    confirmDialog = page.getByRole("dialog", { name: "请确认", exact: true });
    await confirmDialog
      .getByRole("button", { name: "放弃修改", exact: true })
      .click();
    await dialog.waitFor({ state: "hidden" });
    await page.goto("http://enrollment.test/admin/clusters-nodes");
    await capture("11-node-management-list");
    await page
      .getByRole("checkbox", { name: "选择节点 node-a", exact: true })
      .check();
    await page
      .getByRole("checkbox", { name: "选择节点 node-b", exact: true })
      .check();
    await page
      .getByRole("button", { name: "批量设置 (2)", exact: true })
      .click();
    dialog = page.getByRole("dialog", {
      name: "批量编辑管理属性",
      exact: true,
    });
    await dialog.getByRole("button", { name: /地理位置/ }).click();
    await dialog
      .locator(".admin-node-batch-field")
      .first()
      .locator("input")
      .fill("batch-city");
    await capture("12-batch-property-dialog");
    await dialog.getByRole("button", { name: "预览变更", exact: true }).click();
    await dialog.getByText("确认变更预览", { exact: true }).waitFor();
    await capture("13-batch-preview");
    assert.equal(batchWrites.length, 0);
    await dialog.getByRole("button", { name: "确认应用", exact: true }).click();
    await dialog
      .getByRole("button", { name: "仅重试失败项", exact: true })
      .waitFor();
    assert.equal(node.metadata.annotations["rlark.io/city"], "batch-city");
    await capture("14-batch-partial-failure");
    batchFailure = false;
    await dialog
      .getByRole("button", { name: "仅重试失败项", exact: true })
      .click();
    await dialog
      .locator(".node-batch-results")
      .getByText(/node-b.*成功/)
      .waitFor();
    assert.deepEqual(batchWrites, ["node-a", "node-b", "node-b"]);
    await capture("15-batch-retry-results");
    assert.equal(
      await dialog
        .getByRole("button", { name: "仅重试失败项", exact: true })
        .count(),
      0,
    );
    if (process.env.SCREENSHOT_OUT)
      await page.screenshot({ path: process.env.SCREENSHOT_OUT });

    // Full product table: real saved-record API, failed refresh and recovery.
    scope.managementMode = "ClusterAgent";
    node.spec.runtime.type = "Kubernetes";
    node.metadata.labels["rlark.io/enabled"] = "true";
    nodeB.metadata.labels["rlark.io/enabled"] = "true";
    await page.goto("http://enrollment.test/admin/clusters-list/rlark-lab");
    await page.getByRole("tab", { name: "概览", exact: true }).click();
    await capture("16-cluster-overview");
    await page.getByRole("tab", { name: "节点资源", exact: true }).click();
    await capture("17-cluster-node-resources");
    await page.getByRole("tab", { name: "接入管理", exact: true }).click();
    await page
      .getByRole("button", { name: "查看部署材料", exact: true })
      .waitFor();
    await capture("18-cluster-agent-credential-records");
    await page.getByLabel("搜索接入凭据").fill("not-matching");
    await page.getByText("没有匹配的凭据", { exact: true }).waitFor();
    await capture("19-credential-search-empty");
    await page.getByLabel("搜索接入凭据").fill("");
    await page.getByLabel("凭据状态筛选").selectOption("unknown");
    assert.equal(
      await page
        .getByRole("button", { name: "吊销", exact: true })
        .isDisabled(),
      true,
    );
    let release;
    credentialReadGate = new Promise((resolve) => {
      release = resolve;
    });
    await page.getByRole("button", { name: "刷新列表", exact: true }).click();
    await page.getByText("正在刷新凭据记录", { exact: true }).waitFor();
    assert.equal(
      await page
        .getByRole("button", { name: "查看部署材料", exact: true })
        .count(),
      1,
    );
    await capture("20-credential-refresh-mask");
    credentialListFailure = true;
    release();
    credentialReadGate = undefined;
    await page
      .getByRole("alert")
      .filter({ hasText: "credential list unavailable" })
      .waitFor();
    await capture("21-credential-refresh-failure");
    credentialListFailure = false;
    await page.getByRole("button", { name: "刷新列表", exact: true }).click();
    await page.locator(".credential-table-region[aria-busy=false]").waitFor();
    assert.equal(await page.getByRole("alert").count(), 0);
    await page
      .getByRole("button", { name: "查看部署材料", exact: true })
      .click();
    dialog = page.getByRole("dialog", {
      name: "现有集群部署材料",
      exact: true,
    });
    await dialog.locator(".enrollment-text").waitFor();
    assert.equal(
      await dialog.getByText("TEST-PRIVATE-KEY", { exact: true }).count(),
      0,
    );
    await capture("22-stored-deployment-dialog");
    await page.keyboard.press("Escape");
    await page
      .getByRole("dialog", { name: "请确认", exact: true })
      .getByRole("button", { name: "关闭并放弃", exact: true })
      .click();
    await page
      .getByRole("button", { name: "添加接入凭据", exact: true })
      .click();
    dialog = page.getByRole("dialog", {
      name: "签发集群接入凭据",
      exact: true,
    });
    assert.equal(await dialog.getByLabel("集群 ID").isDisabled(), true);
    assert.equal(await dialog.getByLabel("集群 ID").inputValue(), "lab");
    await capture("23-existing-cluster-issuance-dialog");
    await page.keyboard.press("Escape");
    await page.setViewportSize({ width: 960, height: 1000 });
    assert.equal(
      await page
        .locator(".credential-table-wrap")
        .evaluate((element) => getComputedStyle(element).overflowX),
      "auto",
    );
    assert.equal(
      await page.evaluate(
        () => document.documentElement.scrollWidth <= window.innerWidth,
      ),
      true,
    );
    await capture("24-credential-table-narrow");
    const credentialPanelBox = await page
      .locator(".credential-management-panel")
      .boundingBox();
    assert.ok(
      credentialPanelBox &&
        credentialPanelBox.x + credentialPanelBox.width <= 960,
    );
    const narrowAddBox = await page
      .getByRole("button", { name: "添加接入凭据", exact: true })
      .boundingBox();
    assert.ok(narrowAddBox && narrowAddBox.x + narrowAddBox.width <= 960);
    await page.goto(
      "http://enrollment.test/admin/clusters-nodes/rlark-lab%2Fnode-a",
    );
    await page.getByRole("tab", { name: "数据面元数据", exact: true }).click();
    const nativeRow = page
      .getByRole("row")
      .filter({ hasText: "example.com/external" });
    assert.equal(
      await nativeRow
        .getByRole("button", { name: "单次编辑", exact: true })
        .isDisabled(),
      true,
    );
    delete node.spec.nodeLabels["example.com/external"];
    await page.reload();
    await page.getByRole("tab", { name: "数据面元数据", exact: true }).click();
    assert.equal(
      await nativeRow
        .getByRole("button", { name: "单次编辑", exact: true })
        .isDisabled(),
      false,
    );
    await capture("25-kubernetes-metadata-narrow");
    await page.setViewportSize({ width: 1440, height: 1000 });
    await page.evaluate(() => {
      localStorage.setItem("rlark-language", JSON.stringify("en"));
      localStorage.setItem("rlark-theme", JSON.stringify("dark"));
    });
    await page.goto("http://enrollment.test/admin/clusters-list/rlark-lab");
    await page
      .getByRole("tab", { name: "Access management", exact: true })
      .click();
    await page
      .getByRole("button", { name: "View material", exact: true })
      .waitFor();
    await capture("26-credential-table-english-dark");
    assert.equal(await page.locator(".app-shell.theme-dark").count(), 1);
    await page.evaluate(() => {
      localStorage.setItem("rlark-language", JSON.stringify("zh"));
      localStorage.setItem("rlark-theme", JSON.stringify("light"));
    });
    await page.goto("http://enrollment.test/clusters-management/rlark-lab");
    await page.getByRole("tab", { name: "概览", exact: true }).waitFor();
    assert.equal(
      await page.getByRole("tab", { name: "接入管理", exact: true }).count(),
      0,
    );
    assert.equal(
      await page
        .getByRole("button", { name: "添加接入凭据", exact: true })
        .count(),
      0,
    );
    await capture("27-user-cluster-overview");
    await page.getByRole("tab", { name: "节点资源", exact: true }).click();
    await capture("28-user-cluster-node-resources");
    await page
      .getByRole("button", { name: "查看节点 node-b", exact: true })
      .click();
    await page.waitForURL(/\/nodes\/rlark-lab%2Fnode-b$/);
    await page.getByRole("button", { name: /返回节点列表/ }).waitFor();
    await capture("29-user-node-overview");
    await page.goto("http://enrollment.test/clusters-nodes/node-b");
    await page.getByRole("button", { name: /返回节点列表/ }).waitFor();
    if (process.env.SCREENSHOT_DIR) {
      await fs.writeFile(
        path.join(process.env.SCREENSHOT_DIR, "capture-evidence.json"),
        JSON.stringify({ captures, errors, backendAcceptance: false }, null, 2),
      );
      const titles = [
        "集群管理中的创建面板",
        "空集群创建结果",
        "节点服务凭据列表边界",
        "凭据签发失败",
        "默认遮罩的凭据交付",
        "管理员节点概览",
        "节点调度确认弹窗",
        "管理属性摘要",
        "管理属性编辑",
        "节点服务元数据置灰操作",
        "元数据维护编辑",
        "节点管理列表",
        "批量属性编辑",
        "批量变更预览",
        "批量部分失败",
        "仅重试失败项",
        "管理员集群概览",
        "管理员节点资源",
        "真实保存记录的凭据表",
        "凭据搜索空态",
        "凭据刷新遮罩",
        "凭据刷新失败保留记录",
        "既有部署材料浮动面板",
        "已有集群签发面板",
        "窄屏凭据表",
        "窄屏 Kubernetes 元数据",
        "英文深色凭据表",
        "用户集群概览",
        "用户节点资源",
        "用户节点概览",
      ];
      await fs.writeFile(
        path.join(process.env.SCREENSHOT_DIR, "index.html"),
        `<!doctype html><html lang="zh-CN"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>本分支前端页面审查</title><style>body{margin:0;background:#f5f6fb;color:#20283e;font:14px/1.7 system-ui}main{max-width:1440px;margin:auto;padding:32px}h1{margin:0}a{color:#7545dc}header{margin-bottom:28px}section{display:grid;grid-template-columns:repeat(auto-fit,minmax(340px,1fr));gap:24px}article{border:1px solid #e5e8f0;border-radius:12px;background:white;overflow:hidden}article h2{font-size:16px;margin:16px}img{display:block;width:100%}article p{margin:16px;color:#69758d}.scope{padding:16px;border:1px solid #e5e8f0;border-radius:10px;background:white}</style><main><header><h1>集群／节点管理与接入：分支页面审查</h1><p>${captures.length} 张工作区生产构建截图 · <a href="README.md">审查范围与结论</a> · <a href="capture-evidence.json">捕获证据</a></p><p class="scope">正式页面布局与交互审查，不是原型。API 返回为 fixtures，不证明真实签发、部署或 Agent 应用。节点凭据历史、吊销和删除记录仍未支持，页面保留置灰操作，不填模拟历史。点击图片查看原尺寸。</p></header><section>${captures.map((item, i) => `<article><h2>${i + 1}. ${titles[i]}</h2><a href="${item.file}"><img src="${item.file}" alt="${titles[i]}" loading="lazy"></a><p>${item.viewport.width} × ${item.viewport.height} · 生产前端 / API fixtures</p></article>`).join("")}</section></main></html>`,
      );
    }
    assert.deepEqual(errors, []);
    console.log(
      "Production bundle: cluster creation dialog, credential tables and failure recovery, node tabs, metadata boundaries, batch retry, narrow layouts, English/dark and user views passed (API fixtures, not backend acceptance).",
    );
  } finally {
    await browser.close();
  }
})().catch((error) => {
  console.error(error);
  process.exitCode = 1;
});

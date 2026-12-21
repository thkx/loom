const { test, expect } = require("@playwright/test");
const { execFileSync, spawn } = require("node:child_process");
const { createServer } = require("node:http");
const { mkdtemp, mkdir, rm } = require("node:fs/promises");
const { tmpdir } = require("node:os");
const path = require("node:path");

let root;
let worker;
let provider;
let baseURL;
let controlURL;
let providerRequests = 0;
let providerRequestPaths = [];
let workerStderr = "";

async function listen(server) {
  await new Promise((resolve, reject) => {
    server.once("error", reject);
    server.listen(0, "127.0.0.1", resolve);
  });
  return server.address().port;
}

async function waitForWorkspaceURL(child) {
  return new Promise((resolve, reject) => {
    let output = "";
    const timeout = setTimeout(() => reject(new Error("Loom Worker did not announce its UI URL. stderr: " + output)), 20000);
    child.stderr.setEncoding("utf8");
    child.stderr.on("data", chunk => {
      output += chunk;
      const match = output.match(/Loom workspace UI: http:\/\/(127\.0\.0\.1:\d+)/);
      if (match) {
        clearTimeout(timeout);
        resolve("http://" + match[1]);
      }
    });
    child.once("exit", code => {
      clearTimeout(timeout);
      reject(new Error("Loom Worker exited before startup (code " + code + "). stderr: " + output));
    });
    child.once("error", error => {
      clearTimeout(timeout);
      reject(error);
    });
  });
}

async function waitForControlURL() {
  const pattern = /控制端口已开启：http:\/\/(127\.0\.0\.1:\d+)\/steer/;
  const existing = workerStderr.match(pattern);
  if (existing) return "http://" + existing[1];
  return new Promise((resolve, reject) => {
    const timeout = setTimeout(() => reject(new Error("Loom Worker did not announce its control API. stderr: " + workerStderr)), 20000);
    const onData = chunk => {
      const match = workerStderr.match(pattern);
      if (match) {
        clearTimeout(timeout);
        worker.stderr.off("data", onData);
        resolve("http://" + match[1]);
      }
    };
    worker.stderr.on("data", onData);
  });
}

async function approveBrowserTestTools(url, signal) {
  const allowedTools = new Set(["write_file", "accept_child_artifact"]);
  while (!signal.aborted) {
    try {
      const response = await fetch(url + "/pending", { signal });
      if (response.ok) {
        const pending = await response.json();
        for (const request of pending) {
          const tool = request.tool || request.Tool;
          const id = request.id || request.ID;
          if (!allowedTools.has(tool) || !id) continue;
          await fetch(url + "/approve", {
            method: "POST",
            headers: { "content-type": "application/json" },
            body: JSON.stringify({ id, approve: true, note: "approved by deterministic browser E2E" }),
            signal
          });
        }
      }
    } catch (error) {
      if (signal.aborted) break;
    }
    await new Promise(resolve => setTimeout(resolve, 50));
  }
}

function findCapturedArtifactRef(value) {
  if (Array.isArray(value)) {
    for (const item of value) {
      const found = findCapturedArtifactRef(item);
      if (found) return found;
    }
    return "";
  }
  if (!value || typeof value !== "object") return "";
  if (value.kind === "file" && typeof value.ref === "string" && value.ref.trim()) return value.ref;
  for (const child of Object.values(value)) {
    const found = findCapturedArtifactRef(child);
    if (found) return found;
  }
  return "";
}

function toolResultFor(messages, toolCallID) {
  const result = [...messages].reverse().find(message =>
    message.role === "tool" && message.tool_call_id === toolCallID
  );
  return result ? String(result.content) : "";
}

test.beforeAll(async () => {
  root = await mkdtemp(path.join(tmpdir(), "loom-browser-e2e-"));
  const workspace = path.join(root, "workspace");
  const configHome = path.join(root, "config");
  await mkdir(workspace, { recursive: true });
  await mkdir(configHome, { recursive: true });

  // Child workspace snapshots require a clean, committed Git source tree.
  execFileSync("git", ["init"], { cwd: workspace, stdio: "ignore" });
  execFileSync("git", ["config", "user.name", "Loom Browser E2E"], { cwd: workspace });
  execFileSync("git", ["config", "user.email", "loom-browser-e2e@example.invalid"], { cwd: workspace });
  execFileSync("git", ["commit", "--allow-empty", "-m", "Initialize browser E2E workspace"], { cwd: workspace, stdio: "ignore" });

  provider = createServer(async (req, res) => {
    providerRequests++;
    providerRequestPaths.push(req.url);
    let body = "";
    for await (const chunk of req) body += chunk;
    const request = body ? JSON.parse(body) : {};
    const messages = request.messages || [];
    const isClassifier = messages.some(message =>
      message.role === "system" && String(message.content).includes("判断下面这句话属于哪一档")
    );
    const isArtifactGoal = messages.some(message =>
      message.role === "user" && String(message.content).includes("Artifact 浏览器交付验收")
    );
    const isDynamicGoal = messages.some(message =>
      message.role === "user" &&
      (String(message.content).includes("动态委派验收") ||
        String(message.content).includes("Completed prerequisite reports:") || isArtifactGoal)
    );
    const toolNames = (request.tools || []).map(tool => tool.function && tool.function.name).filter(Boolean);
    const hasDelegationTool = toolNames.includes("delegate_tasks");
    const hasChildArtifactTools = toolNames.includes("write_file") && toolNames.includes("capture_artifact");
    const lastToolCallID = messages.filter(message => message.role === "tool").at(-1)?.tool_call_id || "";
    const toolResultContent = messages
      .filter(message => message.role === "tool")
      .map(message => String(message.content))
      .join("\\n");
    const hasToolResult = toolResultContent.length > 0;
    const hasResearchDependency = messages.some(message =>
      message.role === "user" &&
      String(message.content).includes("Completed prerequisite reports:") &&
      String(message.content).includes("Child Agent completed delegated research.")
    );
    let message;
    if (isClassifier) {
      message = { role: "assistant", content: isDynamicGoal ? "dynamic_plan" : "single_agent" };
    } else if (hasChildArtifactTools) {
      if (lastToolCallID === "artifact-write-call") {
        message = {
          role: "assistant", content: "",
          tool_calls: [{
            id: "artifact-capture-call", type: "function",
            function: { name: "capture_artifact", arguments: JSON.stringify({ path: "deliverable.txt" }) }
          }]
        };
      } else if (lastToolCallID === "artifact-capture-call") {
        message = { role: "assistant", content: "Child deliverable written and captured as an artifact." };
      } else {
        message = {
          role: "assistant", content: "",
          tool_calls: [{
            id: "artifact-write-call", type: "function",
            function: { name: "write_file", arguments: JSON.stringify({
              path: "deliverable.txt", content: "Loom browser artifact delivery verified."
            }) }
          }]
        };
      }
    } else if (isArtifactGoal && hasDelegationTool && hasToolResult) {
      if (lastToolCallID === "artifact-delegate-call") {
        let artifactRef = "";
        try {
          artifactRef = findCapturedArtifactRef(JSON.parse(toolResultFor(messages, "artifact-delegate-call")));
        } catch (error) {
          throw new Error("Browser E2E could not decode the Child artifact report: " + toolResultContent);
        }
        if (!artifactRef) throw new Error("Child report did not include a captured artifact ref: " + toolResultContent);
        message = {
          role: "assistant", content: "",
          tool_calls: [{
            id: "artifact-read-call", type: "function",
            function: { name: "read_child_artifact", arguments: JSON.stringify({ ref: artifactRef }) }
          }]
        };
      } else if (lastToolCallID === "artifact-read-call") {
        let artifactRef = "";
        try {
          artifactRef = JSON.parse(toolResultFor(messages, "artifact-read-call")).ref_id || "";
        } catch (error) {
          throw new Error("Browser E2E could not decode the artifact read result: " + toolResultContent);
        }
        if (!artifactRef) throw new Error("Artifact read result did not include ref_id: " + toolResultContent);
        message = {
          role: "assistant", content: "",
          tool_calls: [{
            id: "artifact-accept-call", type: "function",
            function: { name: "accept_child_artifact", arguments: JSON.stringify({
              ref: artifactRef, target_name: "browser-deliverable.txt"
            }) }
          }]
        };
      } else if (lastToolCallID === "artifact-accept-call") {
        message = { role: "assistant", content: "Parent accepted the Child artifact and published browser-deliverable.txt." };
      } else {
        message = { role: "assistant", content: "Parent received the Child artifact execution report." };
      }
    } else if (isArtifactGoal && hasDelegationTool && !hasToolResult) {
      const plan = {
        version: 1,
        tasks: [{
          id: "artifact-delivery",
          agent: "coder",
          objective: "Create deliverable.txt containing the exact requested browser artifact text, then capture it as an artifact.",
          acceptance_criteria: ["Capture deliverable.txt as a Child artifact"]
        }]
      };
      message = {
        role: "assistant", content: "",
        tool_calls: [{
          id: "artifact-delegate-call", type: "function",
          function: { name: "delegate_tasks", arguments: JSON.stringify({ plan }) }
        }]
      };
    } else if (isDynamicGoal && hasDelegationTool && !hasToolResult) {
      const plan = {
        version: 1,
        tasks: [{
          id: "research-summary",
          agent: "general",
          objective: "为动态委派验收任务完成第一步研究，并输出初步证据摘要。",
          acceptance_criteria: ["输出一段简短研究摘要"]
        }, {
          id: "synthesis-summary",
          agent: "general",
          objective: "基于前一步的研究报告，形成最终综合结论。",
          acceptance_criteria: ["明确引用前一步报告中的结论"],
          depends_on: ["research-summary"]
        }]
      };
      message = {
        role: "assistant",
        content: "",
        tool_calls: [{
          id: "call_delegate_browser",
          type: "function",
          function: { name: "delegate_tasks", arguments: JSON.stringify({ plan }) }
        }]
      };
    } else if (isDynamicGoal && hasToolResult) {
      message = {
        role: "assistant",
        content: "Parent received delegated reports: " + toolResultContent
      };
    } else if (isDynamicGoal && !hasDelegationTool && hasResearchDependency) {
      message = { role: "assistant", content: "Child synthesis report based on the research result." };
    } else if (isDynamicGoal && !hasDelegationTool) {
      message = { role: "assistant", content: "Child Agent completed delegated research." };
    } else {
      message = { role: "assistant", content: "Loom completed the browser-submitted goal." };
    }
    res.writeHead(200, { "content-type": "application/json" });
    res.end(JSON.stringify({
      id: "chatcmpl-browser-e2e",
      object: "chat.completion",
      created: 1,
      model: request.model || "browser-test-model",
      choices: [{ index: 0, message, finish_reason: message.tool_calls && message.tool_calls.length > 0 ? "tool_calls" : "stop" }],
      usage: { prompt_tokens: 11, completion_tokens: 9, total_tokens: 20 }
    }));
  });
  const providerPort = await listen(provider);

  const binary = path.resolve(process.env.LOOM_E2E_BINARY || ".tmp/loom");
  worker = spawn(binary, [
    "worker",
    "-db", path.join(root, "loom.db"),
    "-workdir", workspace,
    "-submit", "127.0.0.1:0",
    "-poll", "50ms",
    "-sandbox", "local",
    "-ctl", "127.0.0.1:0"
  ], {
    cwd: process.cwd(),
    env: {
      ...process.env,
      XDG_CONFIG_HOME: configHome,
      LOOM_API_KEY: "",
      LOOM_API_BASE: "",
      LOOM_MODEL: "",
      LOOM_PLAN_MODEL: "",
      LOOM_REVIEW_MODEL: ""
    },
    stdio: ["ignore", "ignore", "pipe"]
  });
  worker.stderr.on("data", chunk => { workerStderr += chunk.toString(); });
  baseURL = await waitForWorkspaceURL(worker);
  controlURL = await waitForControlURL();
  process.env.LOOM_TEST_PROVIDER_URL = "http://127.0.0.1:" + providerPort + "/v1";
});

test.afterAll(async () => {
  if (worker && worker.exitCode === null) {
    worker.kill("SIGTERM");
    await Promise.race([
      new Promise(resolve => worker.once("exit", resolve)),
      new Promise(resolve => setTimeout(resolve, 5000))
    ]);
  }
  if (provider) await new Promise(resolve => provider.close(resolve));
  if (root) await rm(root, { recursive: true, force: true });
});

test("first-run setup, connection test, save, goal submission, and final execution result", async ({ page }) => {
  await page.goto(baseURL);
  await expect(page.getByRole("heading", { name: "What would you like to get done?" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Configure a model to start" })).toBeDisabled();
  await page.getByRole("link", { name: /Configure model/ }).click();

  await expect(page.getByRole("heading", { name: "Model provider" })).toBeVisible();
  await page.locator("#base_url").fill(process.env.LOOM_TEST_PROVIDER_URL);
  await page.locator("#api_key").fill("browser-test-key-not-a-real-secret");
  await page.locator("#model").fill("browser-test-model");
  await page.getByRole("button", { name: "Test connection" }).click();
  await expect(page.getByText("Connection test succeeded.")).toBeVisible();
  await expect(page.locator("#base_url")).toHaveValue(process.env.LOOM_TEST_PROVIDER_URL);
  await expect(page.locator("#model")).toHaveValue("browser-test-model");

  await page.locator("#api_key").fill("browser-test-key-not-a-real-secret");
  await page.getByRole("button", { name: "Save and apply" }).click();
  await expect(page.getByText("Settings saved and applied to the running Worker.")).toBeVisible();
  await expect(page.locator("#api_key")).toHaveValue("");
  await expect(page.locator("body")).not.toContainText("browser-test-key-not-a-real-secret");

  await page.getByRole("link", { name: /Workspace Home/ }).click();
  const goal = "解释一下 Loom 的核心目标";
  await page.locator("#task").fill(goal);
  await page.getByRole("button", { name: "Submit goal" }).click();
  await expect(page.getByRole("heading", { name: "Execution details" })).toBeVisible();

  try {
    await expect(page.locator("body")).toContainText("done", { timeout: 20000 });
  } catch (error) {
    throw new Error(`${error.message}\nWorker stderr:\n${workerStderr}\nProvider requests: ${providerRequests} ${JSON.stringify(providerRequestPaths)}`);
  }
  await expect(page.getByText("Model calls")).toBeVisible();
  await expect(page.locator("body")).toContainText("Input11");
  await expect(page.locator("body")).toContainText("Loom completed the browser-submitted goal.");
  await expect(page.locator("body")).not.toContainText("browser-test-key-not-a-real-secret");
  expect(providerRequests).toBeGreaterThanOrEqual(2);
});


test("single-Agent goal classification, execution, and final report", async ({ page }) => {
  await page.goto(baseURL);
  await page.locator("#task").fill("请为我写一段简短的项目介绍");
  await page.getByRole("button", { name: "Submit goal" }).click();
  await expect(page.getByRole("heading", { name: "Execution details" })).toBeVisible();

  try {
    await expect(page.locator("body")).toContainText("done", { timeout: 20000 });
  } catch (error) {
    throw new Error(`${error.message}\nWorker stderr:\n${workerStderr}\nProvider requests: ${providerRequests} ${JSON.stringify(providerRequestPaths)}`);
  }
  await expect(page.locator("body")).toContainText("general");
  await expect(page.locator("body")).toContainText("Loom completed the browser-submitted goal.");
  await expect(page.getByText("Model calls")).toBeVisible();
  await expect(page.locator("body")).toContainText("Input22");
  await expect(page.locator("body")).not.toContainText("browser-test-key-not-a-real-secret");
  expect(providerRequests).toBeGreaterThanOrEqual(4);
});


test("dynamic delegation persists child execution and parent validates its report", async ({ page }) => {
  await page.goto(baseURL);
  await page.locator("#task").fill("请进行动态委派验收：先让子 Agent 研究，再由你整合结果。");
  await page.getByRole("button", { name: "Submit goal" }).click();
  await expect(page.getByRole("heading", { name: "Execution details" })).toBeVisible();

  try {
    await expect(page.locator("body")).toContainText("done", { timeout: 30000 });
  } catch (error) {
    throw new Error(`${error.message}\\nWorker stderr:\\n${workerStderr}\\nProvider requests: ${providerRequests} ${JSON.stringify(providerRequestPaths)}`);
  }
  await expect(page.locator("body")).toContainText("general");
  await expect(page.locator("body")).toContainText("Child Agent completed delegated research.");
  await expect(page.locator("body")).toContainText("Child synthesis report based on the research result.");
  await expect(page.getByText("Model calls")).toBeVisible();
  await expect(page.locator("body")).not.toContainText("browser-test-key-not-a-real-secret");
  expect(providerRequests).toBeGreaterThanOrEqual(9);
});


test("browser Parent-to-Child artifact publication and download", async ({ page }) => {
  await page.goto(baseURL);
  const goal = "请完成 Artifact 浏览器交付验收：动态委派 coder 子 Agent 写入并捕获交付文件，再由 Parent 接受发布。";
  const approvalAbort = new AbortController();
  const approvalLoop = approveBrowserTestTools(controlURL, approvalAbort.signal);
  try {
    await page.locator("#task").fill(goal);
    await page.getByRole("button", { name: "Submit goal" }).click();
    await expect(page.getByRole("heading", { name: "Execution details" })).toBeVisible();

    try {
      await expect(page.locator("body")).toContainText("done", { timeout: 45000 });
      await expect(page.getByRole("heading", { name: "Artifact publication records" })).toBeVisible();
      await expect(page.getByRole("link", { name: "Download captured artifact" })).toBeVisible();
    } catch (error) {
      throw new Error(`${error.message}\\nWorker stderr:\\n${workerStderr}\\nProvider requests: ${providerRequests} ${JSON.stringify(providerRequestPaths)}`);
    }

    const downloadLink = page.getByRole("link", { name: "Download captured artifact" });
    const downloadURL = await downloadLink.getAttribute("href");
    const responsePromise = page.waitForResponse(response =>
      response.url().includes("/artifact/download") && response.request().method() === "GET"
    );
    const downloadPromise = page.waitForEvent("download");
    await downloadLink.click();
    const response = await responsePromise;
    const responseBody = await response.body();
    const responseHeaders = response.headers();
    expect(response.status(), `artifact download failed: ${response.status()} ${response.statusText()} URL=${response.url()} body=${responseBody.toString("utf8")} link=${downloadURL}`).toBe(200);
    expect(responseHeaders["content-disposition"]).toContain("browser-deliverable.txt");
    expect(responseHeaders["content-length"]).toBe(String(Buffer.byteLength("Loom browser artifact delivery verified.")));
    expect(responseBody.toString("utf8")).toBe("Loom browser artifact delivery verified.");
    const download = await downloadPromise;
    expect(download.suggestedFilename()).toBe("browser-deliverable.txt");
    const downloadPath = await download.path();
    const { readFile } = require("node:fs/promises");
    const bytes = await readFile(downloadPath);
    expect(bytes.toString("utf8")).toBe("Loom browser artifact delivery verified.");
    expect(bytes.length).toBe(Buffer.byteLength("Loom browser artifact delivery verified."));
    await expect(page.locator("body")).toContainText("Parent accepted the Child artifact");
  } finally {
    approvalAbort.abort();
    await approvalLoop;
  }
});

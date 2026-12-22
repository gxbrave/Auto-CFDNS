import { test, expect } from "@playwright/test";
import { spawn } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { randomBytes } from "node:crypto";

test("两种优选模式独立保存，节点保密并支持上传校验和删除", async ({
  page,
  request,
}) => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "acf-node-"));
  const addr = "127.0.0.1:17887";
  const url = "http://" + addr;
  const secret = randomBytes(18).toString("hex");
  const node =
    "proxies:\n- type: trojan\n  server: origin.example.org\n  port: 443\n  password: " +
    secret;
  const child = spawn("../dist/autocfdns", ["-data", dir], {
    env: { ...process.env, ACF_INITIAL_LISTEN: addr },
  });
  const errors: string[] = [];
  page.on("pageerror", (e) => errors.push(e.message));
  page.on("dialog", (d) => d.accept());
  try {
    await expect
      .poll(async () =>
        request
          .get(url + "/healthz")
          .then((r) => r.ok())
          .catch(() => false),
      )
      .toBe(true);
    expect((await request.get(url + "/api/mihomo")).status()).toBe(401);
    await page.goto(url);
    await page.locator("input").first().fill("admin");
    await page.locator("input").last().fill(randomBytes(18).toString("hex"));
    await page.getByText("创建账户并登录").click();
    const nav = () => page.locator("nav").getByText("优选设置").click();
    await nav();
    const mode = page.getByRole("button", { name: "节点优选", exact: true });
    await mode.click();
    const state = page.locator(".save-state");
    await expect(state).toHaveText("待补全");
    await expect(page.getByText("未安装", { exact: true })).toBeVisible();
    const file = page.getByLabel("选择 mihomo 内核");
    await file.setInputFiles({
      name: "wrong.gz",
      mimeType: "application/gzip",
      buffer: Buffer.from("wrong"),
    });
    await expect(page.getByRole("alert")).toContainText("SHA-256");
    if (process.env.ACF_TEST_MIHOMO) {
      await file.setInputFiles(process.env.ACF_TEST_MIHOMO);
      await expect(page.locator(".core-state")).toContainText("v1.");
    }
    const proxy = page.getByLabel("测速节点");
    await proxy.fill(node);
    await proxy.blur();
    await expect(state).toHaveText("已保存，待重启");
    await expect(proxy).toHaveValue("");
    const max = page.getByLabel("下载速度上限");
    await max.fill("15");
    await max.blur();
    await expect(state).toHaveText("已保存，待重启");
    const config = async () =>
      (await page.request.get(url + "/api/config")).json();
    const c = await config();
    expect(JSON.stringify(c)).not.toContain(secret);
    expect(c.hasNode).toBe(true);
    expect(c.config.mode).toBe("node");
    expect(c.config.node.max_download_speed_mb_per_sec).toBe(15);
    expect(c.config.node.trigger_latency_threshold_ms).toBe(1000);
    expect(c.config.optimization.trigger_latency_threshold_ms).toBe(200);
    await page.route("**/api/optimizer/download", (route) => {
      expect(route.request().postDataJSON().node).toBe(true);
      return route.fulfill({
        contentType: "application/x-ndjson",
        body:
          [0, 1, 2, 3]
            .map((Index) =>
              JSON.stringify({
                Index,
                NodeLatency: 125.123,
                Speed: 2,
                Elapsed: 1,
                Bytes: 2097152,
              }),
            )
            .join("\n") + "\n",
      });
    });
    await page.getByLabel("测试 IP").fill("1.1.1.1");
    await page.getByRole("button", { name: "下载测速", exact: true }).click();
    await expect(page.getByText(/204 125.12 ms/)).toBeVisible();
    await expect(page.locator(".comparison")).toHaveCount(4);
    await page.getByText("重启服务").click();
    await expect(state).toHaveText("配置已生效", { timeout: 6500 });
    await expect(
      page.getByRole("button", { name: "IP 连通性检测", exact: true }),
    ).toBeVisible();
    await nav();
    await expect(proxy).toHaveValue("");
    await page.setViewportSize({ width: 375, height: 810 });
    await expect(max).toHaveValue("15");
    expect(
      await page.evaluate(() => document.body.scrollWidth),
    ).toBeLessThanOrEqual(375);
    await page.getByText("删除节点").click();
    await expect(state).toHaveText("已保存，待重启");
    const after = await config();
    expect(after.config.mode).toBe("cfst");
    expect(after.hasNode).toBe(false);
    expect(
      fs.readFileSync(path.join(dir, "config.yaml"), "utf8"),
    ).not.toContain(secret);
    expect(errors).toEqual([]);
  } finally {
    await page.close();
    child.kill("SIGTERM");
    if (child.exitCode === null && child.signalCode === null)
      await new Promise((resolve) => child.on("exit", resolve));
    fs.rmSync(dir, { recursive: true, force: true });
  }
});

import { test, expect } from "@playwright/test";
import { spawn } from "node:child_process";
import fs from "node:fs";
import { createServer, type Socket } from "node:net";
import os from "node:os";
import path from "node:path";
import { randomBytes } from "node:crypto";

test("初始化、六个页面、自动保存、重启和改密", async ({ page, request }) => {
  test.setTimeout(60000);
  const data = fs.mkdtempSync(path.join(os.tmpdir(), "autocfdns-e2e-"));
  const addr = "127.0.0.1:17826";
  const url = "http://" + addr;
  // Hold the provider lookup locally until the service cancels it.
  const sockets = new Set<Socket>();
  const proxy = createServer((socket) => {
    sockets.add(socket);
    socket.on("close", () => sockets.delete(socket));
    socket.on("error", () => socket.destroy());
    socket.resume();
  });
  await new Promise<void>((resolve) => proxy.listen(0, "127.0.0.1", resolve));
  const address = proxy.address();
  if (!address || typeof address === "string") throw Error("no proxy address");
  const child = spawn("../dist/autocfdns", ["-data", data], {
    env: {
      ...process.env,
      ACF_INITIAL_LISTEN: addr,
      HTTPS_PROXY: "http://127.0.0.1:" + address.port,
      NO_PROXY: "",
      no_proxy: "",
    },
    stdio: "inherit",
  });
  const errors: string[] = [];
  page.on("pageerror", (e) => errors.push(e.message));
  let message = "";
  page.on("dialog", (d) => {
    message = d.message();
    return d.accept();
  });
  try {
    await expect
      .poll(async () => {
        try {
          return (await request.get(url + "/healthz")).ok();
        } catch {
          return false;
        }
      })
      .toBeTruthy();
    expect((await request.get(url + "/api/config")).status()).toBe(401);
    await page.goto(url);
    const password = randomBytes(18).toString("hex");
    await page.locator("input").first().fill("Admin");
    await page.locator("input").last().fill(password);
    await page.getByText("创建账户并登录").click();
    const nav = async (name: string) => {
      await page.locator("nav").getByText(name).click();
      await expect(page.locator("h1")).toHaveText(name);
      await page.waitForTimeout(450);
    };
    await page.getByText("添加规则").click();
    await expect(page.getByText("已保存，待重启")).toBeVisible();
    await page.locator("article select").first().selectOption("interval");
    await page.getByText("周日", { exact: true }).click();
    await expect
      .poll(() => fs.readFileSync(path.join(data, "config.yaml"), "utf8"))
      .toContain("type: interval");
    await nav("优选设置");
    await expect(page.locator(".endpoint")).toHaveCount(4);
    await page.locator(".endpoint").first().getByLabel("下移地址").click();
    const urls = await page
      .locator(".endpoint select")
      .evaluateAll((els) => els.map((el) => (el as HTMLSelectElement).value));
    let sent: unknown;
    await page.route("**/api/optimizer/download", (route) => {
      sent = route.request().postDataJSON();
      return route.fulfill({
        contentType: "application/x-ndjson",
        body:
          urls
            .map((_, Index) =>
              JSON.stringify({
                Index,
                Speed: Index * 3,
                Elapsed: 1,
                Bytes: 1048576,
                Error: Index === 0 ? "HTTP 404" : "",
              }),
            )
            .join("\n") + "\n",
      });
    });
    await page.getByLabel("测试 IP").fill("1.1.1.1");
    await page.getByLabel("每个地址测速时间").fill("1");
    await page.getByRole("button", { name: "下载测速", exact: true }).click();
    await expect(page.locator(".comparison").first()).toContainText("HTTP 404");
    await expect(page.locator(".comparison").last()).toContainText("9.00 MB/s");
    expect(sent).toEqual({ ip: "1.1.1.1", seconds: 1, urls });
    await page.getByText("预估数量").click();
    await expect(page.getByText(/本轮预估/)).toBeVisible();
    const state = page.locator(".save-state");
    const detail = page.locator(".save-detail");
    await expect(state).toHaveText("已保存，待重启");
    let writes = 0;
    page.on("request", (req) => {
      if (req.method() === "PUT" && req.url() === url + "/api/config") writes++;
    });
    await page.getByText("添加地址").click();
    await expect(state).toHaveText("待补全");
    await page.waitForTimeout(650);
    expect(writes).toBe(0);
    await page.getByLabel("移除地址").last().click();
    await expect(state).toHaveText("已保存，待重启");
    writes = 0;
    await nav("解析设置");
    await page.getByText("添加解析卡片").click();
    await expect(state).toHaveText("待补全");
    await page.waitForTimeout(650);
    await expect(detail).toHaveCount(0);
    const field = page.locator("textarea");
    const position = () =>
      field.evaluate((el) => el.getBoundingClientRect().top + window.scrollY);
    const initialY = await position();
    await state.click();
    await expect(detail).toContainText("解析域名");
    expect(await position()).toBe(initialY);
    await page.getByText("重启服务").click();
    await expect(detail).toContainText("解析域名");
    await field.fill("example.org");
    await field.blur();
    await page.getByText("只读预检").click();
    await expect(detail).toContainText("API Token");
    const secret = randomBytes(20).toString("hex");
    const token = page.locator("input[type=password]");
    await token.fill(secret.slice(0, 8));
    await page.waitForTimeout(700);
    await expect(state).toHaveText("正在编辑");
    expect(writes).toBe(0);
    await token.fill(secret);
    await field.fill("example.org\nwww.example.org");
    await page.waitForTimeout(700);
    expect(writes).toBe(0);
    await field.blur();
    await expect(state).toHaveText("已保存，待重启");
    expect(writes).toBe(1);
    expect(await position()).toBe(initialY);
    const ttl = page.getByPlaceholder("auto", { exact: true });
    await ttl.fill("1");
    await ttl.press("Enter");
    await expect(state).toHaveText("请检查配置");
    await expect(detail).toHaveCount(0);
    await state.click();
    await expect(detail).toContainText("TTL");
    expect(await position()).toBe(initialY);
    await page.route("**/api/config", (route) => route.abort(), { times: 1 });
    await ttl.fill("300");
    await ttl.blur();
    await expect(state).toHaveText("保存失败");
    await expect(detail).toContainText("无法连接服务");
    expect(await position()).toBe(initialY);
    await detail.getByText("重试保存").click();
    await expect(state).toHaveText("已保存，待重启");
    await expect(detail).toHaveCount(0);
    expect(await position()).toBe(initialY);
    await expect
      .poll(() => fs.readFileSync(path.join(data, "config.yaml"), "utf8"))
      .toContain("www.example.org");
    expect((await page.request.get(url + "/api/config")).status()).toBe(200);
    expect(
      await (await page.request.get(url + "/api/config")).text(),
    ).not.toContain(secret);
    await page.getByText("重启服务").click();
    await expect(page.getByText("配置已生效")).toBeVisible({ timeout: 12000 });
    await expect(page.getByText("Admin", { exact: true })).toBeVisible();
    await nav("解析设置");
    await expect(token).toHaveValue("");
    await ttl.fill("600");
    await ttl.press("Enter");
    await expect(state).toHaveText("已保存，待重启");
    expect(fs.readFileSync(path.join(data, "config.yaml"), "utf8")).toContain(
      secret,
    );
    const line = page.getByLabel("解析线路");
    await expect(line).toHaveCount(0);
    await page.getByText("添加解析卡片").click();
    await page.getByLabel("服务商").last().selectOption("aliyun");
    await expect(line).toHaveValue("default");
    expect(
      await line
        .locator("option")
        .evaluateAll((options) =>
          options.map((o) => [o.textContent, (o as HTMLOptionElement).value]),
        ),
    ).toEqual([
      ["默认", "default"],
      ["中国移动", "mobile"],
      ["中国联通", "unicom"],
      ["中国电信", "telecom"],
      ["中国教育网", "edu"],
      ["中国广电网", "btvn"],
      ["中国鹏博士", "drpeng"],
      ["境外", "oversea"],
    ]);
    await line.selectOption({ label: "中国广电网" });
    await page.getByLabel("AccessKey ID").fill(randomBytes(12).toString("hex"));
    await page
      .getByLabel("AccessKey Secret")
      .fill(randomBytes(20).toString("hex"));
    await page.getByLabel("解析域名").last().fill("test.example.net");
    await page.getByLabel("解析域名").last().blur();
    await expect(state).toHaveText("已保存，待重启");
    const configFile = path.join(data, "config.yaml");
    expect(fs.readFileSync(configFile, "utf8")).toContain("line: btvn");
    await page.reload();
    await nav("解析设置");
    await expect(line).toHaveValue("btvn");
    await line.selectOption({ label: "境外" });
    await expect(state).toHaveText("已保存，待重启");
    expect(fs.readFileSync(configFile, "utf8")).toContain("line: oversea");
    await page.reload();
    await nav("解析设置");
    await expect(line.locator("option:checked")).toHaveText("境外");
    fs.writeFileSync(
      configFile,
      fs
        .readFileSync(configFile, "utf8")
        .replace("line: oversea", "line: cstnet"),
    );
    await page.reload();
    await nav("解析设置");
    await expect(line).toHaveValue("cstnet");
    await expect(line.locator("option:checked")).toContainText("cstnet");
    await ttl.last().fill("900");
    await ttl.last().blur();
    await expect(state).toHaveText("已保存，待重启");
    expect(fs.readFileSync(configFile, "utf8")).toContain("line: cstnet");
    await line.selectOption({ label: "中国鹏博士" });
    await expect(state).toHaveText("已保存，待重启");
    expect(fs.readFileSync(configFile, "utf8")).toContain("line: drpeng");
    await nav("解析历史");
    await expect(page.getByText("暂无历史记录")).toBeVisible();
    await nav("系统日志");
    await expect(page.getByText("系统事件")).toBeVisible();
    const download = page.waitForEvent("download");
    await page.getByText("JSON", { exact: true }).click();
    expect((await download).suggestedFilename()).toBe("logs.json");
    await nav("系统设置");
    await page.getByLabel("当前密码").fill(password);
    await page.getByLabel("新密码").fill(randomBytes(18).toString("hex"));
    await page.getByText("更新账户并撤销旧会话").click();
    await expect(page.getByText(/账户已更新/)).toBeVisible();
    await page.setViewportSize({ width: 375, height: 810 });
    for (const name of [
      "触发设置",
      "优选设置",
      "解析设置",
      "解析历史",
      "系统日志",
      "系统设置",
    ]) {
      await nav(name);
      expect(
        await page.evaluate(() => document.body.scrollWidth),
        name,
      ).toBeLessThanOrEqual(375);
    }
    const retention = page.getByLabel("日志保留天数");
    const fieldY = () =>
      retention.evaluate(
        (el) => el.getBoundingClientRect().top + window.scrollY,
      );
    const mobileY = await fieldY();
    await retention.fill("");
    await retention.blur();
    await expect(state).toHaveText("待补全");
    await state.click();
    await expect(detail).toContainText("保留天数");
    expect(await fieldY()).toBe(mobileY);
    expect(
      await page.evaluate(() => document.body.scrollWidth),
    ).toBeLessThanOrEqual(375);
    await retention.fill("31");
    await retention.press("Enter");
    await expect(state).toHaveText("已保存，待重启");
    expect(await fieldY()).toBe(mobileY);
    await nav("触发设置");
    const boot = (await (await page.request.get(url + "/api/status")).json())
      .boot;
    await page.getByRole("button", { name: "IP 检测", exact: true }).click();
    await expect.poll(() => sockets.size).toBe(1);
    await page.getByText("重启服务").click();
    await expect.poll(() => message).toContain("立即重启");
    await expect(state).toHaveText("配置已生效", { timeout: 6000 });
    expect(sockets.size).toBe(0);
    const after = await (await page.request.get(url + "/api/status")).json();
    expect(after.boot).not.toBe(boot);
    expect(after.id).toBe("");
    const runs = await (
      await page.request.get(url + "/api/history/runs")
    ).json();
    expect(runs[0].status).toBe("interrupted");
    expect(errors).toEqual([]);
  } finally {
    proxy.close();
    for (const socket of sockets) socket.destroy();
    await page.close();
    child.kill("SIGTERM");
    if (child.exitCode === null && child.signalCode === null)
      await new Promise((resolve) => child.on("exit", resolve));
    fs.rmSync(data, { recursive: true, force: true });
  }
});

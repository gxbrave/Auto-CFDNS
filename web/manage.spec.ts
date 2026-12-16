import { test, expect } from "@playwright/test";
import { spawn } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { randomBytes } from "node:crypto";

test("初始化、六个页面、自动保存、重启和改密", async ({ page, request }) => {
  test.setTimeout(60000);
  const data = fs.mkdtempSync(path.join(os.tmpdir(), "autocfdns-e2e-"));
  const addr = "127.0.0.1:17826";
  const url = "http://" + addr;
  const child = spawn("../dist/autocfdns", ["-data", data], {
    env: { ...process.env, ACF_INITIAL_LISTEN: addr },
    stdio: "inherit",
  });
  const errors: string[] = [];
  page.on("pageerror", (e) => errors.push(e.message));
  page.on("dialog", (d) => d.accept());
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
    await page.getByText("预估数量").click();
    await expect(page.getByText(/本轮预估/)).toBeVisible();
    await nav("解析设置");
    await page.getByText("添加解析卡片").click();
    const secret = randomBytes(20).toString("hex");
    await page.locator("input[type=password]").fill(secret);
    await page.locator("textarea").fill("example.org\nwww.example.org");
    await page.locator("textarea").blur();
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
    expect(errors).toEqual([]);
  } finally {
    await page.close();
    child.kill("SIGTERM");
    if (child.exitCode === null && child.signalCode === null)
      await new Promise((resolve) => child.on("exit", resolve));
    fs.rmSync(data, { recursive: true, force: true });
  }
});

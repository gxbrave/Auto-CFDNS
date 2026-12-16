import { expect, test } from "@playwright/test";
import path from "node:path";

test("实时测速、排序和暂停列表、地址切换和结束快照", async ({ page }) => {
  const samples = [
    0.2, 1.2, 6.5, 12.8, 15.34, 17.1, 16.38, 17.92, 17.33, 20.1, 21.3, 19.3,
    22.15, 22.81, 21.85, 23.45, 23.8,
  ];
  const rows = [21.68, 0, 7.66, 13.57, 18.4].map((Speed, i) => ({
    IP: "192.0.2." + (i + 1),
    Speed,
    Completed: Date.UTC(2026, 11, 16, 4, 1, i * 10),
    Latency: 23.18 + i * 3.5,
    Loss: i === 2 ? 25 : 0,
  }));
  const progress = {
    Phase: "下载测速",
    Attempt: "one",
    Host: "download.example.org",
    Total: 11345,
    Done: 11345,
    Timeout: 176,
    Qualified: 5630,
    Downloaded: 5,
    Minimum: 10,
    Passed: 3,
    Target: 10,
    Current: { IP: "192.0.2.6", Latency: 23.62, Loss: 0, Speed: 23.8 },
    Samples: samples,
    Leader: rows[0],
  };
  const status = {
    boot: "boot",
    id: "test",
    progress,
    next: {},
    zone: "Asia/Singapore",
    ping: true,
    version: "test",
  };
  await page.addInitScript(() => {
    (window as any).EventSource = class {
      onmessage?: (e: Event) => void;
      onopen?: () => void;
      constructor() {
        window.addEventListener("progress-test", (e) => this.onmessage?.(e));
        setTimeout(() => this.onopen?.(), 1);
      }
      close() {}
    };
  });
  await page.route("http://localhost:17888/**", (route) => {
    const url = new URL(route.request().url());
    switch (url.pathname) {
      case "/api/auth/status":
        return route.fulfill({ json: { user: "Admin" } });
      case "/api/config":
        return route.fulfill({
          json: { config: { optimization: {}, dns: {}, auth: {} }, rev: "v1" },
        });
      case "/api/status":
        return route.fulfill({ json: status });
      case "/api/tasks/downloads": {
        const end = Number(url.searchParams.get("end"));
        const offset = Number(url.searchParams.get("offset"));
        const desc = url.searchParams.get("desc") === "1";
        const list = Array.from(
          { length: Math.min(96, end - offset) },
          (_, i) => {
            const j = desc ? end - 1 - offset - i : offset + i;
            return (
              rows[j] || {
                ...rows[0],
                IP:
                  "10." +
                  Math.floor(j / 65536) +
                  "." +
                  (Math.floor(j / 256) % 256) +
                  "." +
                  (j % 256),
              }
            );
          },
        );
        if (end === 5 && url.searchParams.get("sort") === "Speed")
          list.sort((a, b) => (desc ? -1 : 1) * (a.Speed - b.Speed));
        return route.fulfill({ json: { rows: list, end, offset } });
      }
      default:
        return route.fulfill({
          path: path.join(
            "dist",
            url.pathname === "/" ? "index.html" : url.pathname,
          ),
        });
    }
  });
  const update = async (s: unknown) =>
    page.evaluate(
      (status) =>
        window.dispatchEvent(
          new MessageEvent("progress-test", {
            data: JSON.stringify({ status }),
          }),
        ),
      s,
    );
  await page.goto("http://localhost:17888");
  const pill = page.getByLabel("查看实时任务");
  await expect(pill).toContainText("23.80 MB/s");
  await pill.click();
  const panel = page.getByRole("dialog");
  await expect(panel.locator("tbody .entry")).toHaveCount(5);
  await expect(panel).toContainText("低于下限");
  await expect(panel).toContainText("无有效速度");
  await expect(panel.locator("polyline")).toBeVisible();
  await page.waitForTimeout(300);
  if (process.env.ACF_SCREENSHOTS)
    await page.screenshot({
      path: path.join(process.env.ACF_SCREENSHOTS, "live-desktop.png"),
    });
  const toggle = panel.getByRole("switch");
  await expect(toggle).toBeChecked();
  await panel.getByText("最终速度", { exact: true }).last().click();
  await expect(panel.locator(".entry").first()).toContainText("21.68");
  await panel.getByText("最终速度", { exact: true }).last().click();
  await expect(panel.locator(".entry").first()).toContainText("0.00 MB/s");
  await panel.getByText("完成时间", { exact: true }).last().click();
  await expect(panel.locator(".entry").first()).toContainText("12:01:40");
  await page.setViewportSize({ width: 375, height: 812 });
  expect(
    await panel.evaluate((el) => el.scrollWidth <= el.clientWidth),
  ).toBeTruthy();
  if (process.env.ACF_SCREENSHOTS)
    await page.screenshot({
      path: path.join(process.env.ACF_SCREENSHOTS, "live-mobile.png"),
    });
  await toggle.click();
  await update({
    ...status,
    progress: {
      ...progress,
      Downloaded: 100000,
      Current: { ...progress.Current, Speed: 11.5 },
    },
  });
  await expect(panel.locator(".rate")).toContainText("11.50");
  await expect(panel.locator(".entry")).toHaveCount(5);
  await expect(panel).toContainText("新增 99995 条");
  await toggle.click();
  await expect(panel.locator(".entry")).toHaveCount(96);
  await expect(panel.locator(".entry").first()).toContainText("10.1.134.159");
  await toggle.click();
  const scroller = panel.locator(".results-scroll");
  await scroller.evaluate((el) => (el.scrollTop = el.scrollHeight));
  await expect(panel.locator(".entry").last()).toContainText("192.0.2.1");
  const pos = await scroller.evaluate((el) => el.scrollTop);
  expect(pos).toBeGreaterThan(7700000);
  await update({
    ...status,
    progress: {
      ...progress,
      Downloaded: 100001,
      Current: { ...progress.Current, Speed: 8.99 },
    },
  });
  await expect(panel.locator(".rate")).toContainText("8.99");
  expect(await scroller.evaluate((el) => el.scrollTop)).toBe(pos);
  await toggle.click();
  await update({
    ...status,
    progress: {
      ...progress,
      Attempt: "two",
      Downloaded: 0,
      Leader: {},
      Current: {},
      Phase: "延迟检测",
      Samples: null,
    },
  });
  await expect(panel.locator("tbody .entry")).toHaveCount(0);
  await expect(panel.locator(".rate")).toHaveCount(0);
  await update({
    ...status,
    id: "",
    progress: {},
    last: {
      ...progress,
      Attempt: "two",
      Best: rows[0].IP,
      Outcome: "success",
      Current: {},
      Samples: null,
    },
  });
  await expect(panel).toContainText("最佳 IP");
  await expect(panel.locator("tbody .entry")).toHaveCount(5);
  await page.keyboard.press("Escape");
  await expect(pill).toHaveCount(0);
  await page.getByRole("button", { name: "最近任务" }).click();
  await expect(panel).toBeVisible();
});

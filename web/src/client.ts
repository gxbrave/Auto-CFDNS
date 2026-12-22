import { ref } from "vue";
export const toast = ref("");
let timer = 0;
export function notify(message: string) {
  toast.value = message;
  clearTimeout(timer);
  timer = window.setTimeout(() => (toast.value = ""), 3200);
}
export class ApiError extends Error {
  constructor(
    public status: number,
    message: string,
  ) {
    super(message);
  }
}
export async function api(
  path: string,
  data?: unknown,
  rev?: string,
  signal?: AbortSignal,
) {
  const r = await fetch("/api/" + path, {
    signal,
    method: rev ? "PUT" : data === undefined ? "GET" : "POST",
    headers: {
      "X-Auto-CFDNS": "1",
      "Content-Type":
        data instanceof File ? "application/octet-stream" : "application/json",
      ...(rev ? { "If-Match": rev } : {}),
    },
    body:
      data instanceof File
        ? data
        : data === undefined
          ? undefined
          : JSON.stringify(data),
  });
  const body = await r.json();
  if (!r.ok) {
    if (r.status === 401 && !path.startsWith("auth/")) location.reload();
    throw new ApiError(r.status, body.error || "请求失败");
  }
  return body;
}
export function lines(s: string) {
  return s
    .split(/\r?\n/)
    .map((v) => v.trim())
    .filter(Boolean);
}
export function uid() {
  return Array.from(crypto.getRandomValues(new Uint32Array(3)), (v) =>
    v.toString(36),
  ).join("");
}
export function time(value: string | number, zone: string) {
  if (!value || String(value).startsWith("0001")) return "暂无";
  return new Date(value).toLocaleString("zh-CN", {
    timeZone: zone,
    hour12: false,
  });
}
export async function copy(text: string) {
  try {
    await navigator.clipboard.writeText(text);
    notify("已复制 " + text);
  } catch {
    const el = document.createElement("textarea");
    el.value = text;
    el.style.position = "fixed";
    el.style.opacity = "0";
    (document.querySelector("dialog[open]") || document.body).append(el);
    el.select();
    const done = document.execCommand("copy");
    el.remove();
    if (done) notify("已复制 " + text);
    else {
      prompt("复制 IP", text);
      return false;
    }
  }
  return true;
}
// https://help.aliyun.com/zh/dns/pubz-resolve-line-enumeration/
export const aliyunLines = new Map([
  ["default", "默认"],
  ["mobile", "中国移动"],
  ["unicom", "中国联通"],
  ["telecom", "中国电信"],
  ["edu", "中国教育网"],
  ["btvn", "中国广电网"],
  ["drpeng", "中国鹏博士"],
  ["oversea", "境外"],
]);

export const levels = ["debug", "info", "warn", "error"];
export const statuses: Record<string, string> = {
  running: "运行中",
  success: "成功",
  failed: "失败",
  partial: "部分成功",
  canceled: "已取消",
  interrupted: "中断",
};
export const params = [
  ["download_count", "下载测速数量", "个"],
  ["download_time_seconds", "单 IP 下载时间", "秒"],
  ["min_download_speed_mb_per_sec", "下载速度下限", "MB/s"],
  ["min_average_latency_ms", "平均延迟下限", "ms"],
  ["max_average_latency_ms", "平均延迟上限", "ms"],
  ["trigger_latency_threshold_ms", "触发优选延迟阈值", "ms"],
  ["max_loss_percent", "丢包率上限", "%"],
];
export const nodeParams = params.map(([key, label, unit]) => [
  key,
  (
    {
      download_count: "目标达标 IP 数量",
      min_average_latency_ms: "TCP 延迟下限",
      max_average_latency_ms: "TCP 延迟上限",
      trigger_latency_threshold_ms: "204 触发优选延迟阈值",
    } as Record<string, string>
  )[key] || label,
  unit,
]);
nodeParams.splice(3, 0, [
  "max_download_speed_mb_per_sec",
  "下载速度上限",
  "MB/s",
]);
export function intervalSeconds(s: string) {
  let seconds = 0;
  for (const m of s.matchAll(/(\d+(?:\.\d+)?)(h|m|s)/g)) {
    seconds += Number(m[1]) * (m[2] === "h" ? 3600 : m[2] === "m" ? 60 : 1);
  }
  return seconds;
}
export function intervalParts(s: string) {
  const seconds = intervalSeconds(s);
  return [
    Math.floor(seconds / 3600),
    Math.floor((seconds % 3600) / 60),
    seconds % 60,
  ];
}
export function changeInterval(t: any, i: number, v: string) {
  const p = intervalParts(t.interval);
  p[i] = Number(v);
  t.interval = p[0] + "h" + p[1] + "m" + p[2] + "s";
}

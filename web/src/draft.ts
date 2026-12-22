import { intervalSeconds, params, nodeParams } from "./client";

// The config API redacts credentials. Only a matching saved card can reuse them.
export function savedProviders(config: any): Map<string, string> {
  return new Map(config.dns.records.map((d: any) => [d.id, d.provider]));
}

// Catch unfinished edits locally. The server remains authoritative for validation.
export function missingField(
  config: any,
  saved: Map<string, string>,
  savedNodePending = false,
): string {
  const { triggers, dns, auth, server, retention } = config;
  for (const [i, card] of dns.records.entries()) {
    const name = `解析卡片 ${i + 1}`;
    if (!card.domains.length) return `${name} 请填写解析域名`;
    if (saved.get(card.id) === card.provider) continue;
    if (card.provider === "cloudflare" && !card.api_token.trim())
      return `${name} 请填写 Cloudflare API Token`;
    if (
      card.provider === "aliyun" &&
      (!card.access_key_id.trim() || !card.access_key_secret.trim())
    )
      return `${name} 请填写阿里云 AccessKey ID 和 Secret`;
  }
  if (config.mode === "node" && !savedNodePending && !config.node.proxy.trim())
    return "请填写一个测速节点";
  for (const optimization of [config.optimization, config.node]) {
    if (!optimization) continue;
    for (const [i, item] of optimization.endpoints.entries()) {
      if (!/^https?:\/\/[^/\s?#]+/i.test(item.value))
        return `测速地址 ${i + 1} 请填写完整的 HTTP 或 HTTPS 地址`;
    }
    for (const [key, name] of optimization === config.node
      ? nodeParams
      : params) {
      if (!Number.isFinite(optimization[key])) return `请填写${name}`;
    }
  }
  for (const [i, rule] of triggers.entries()) {
    if (!rule.weekdays.length) return `规则 ${i + 1} 请至少选择一天`;
    if (rule.type === "weekly" && !rule.time)
      return `规则 ${i + 1} 请填写执行时刻`;
    if (rule.type === "interval" && !intervalSeconds(rule.interval))
      return `规则 ${i + 1} 请填写间隔时长`;
    if (rule.enabled && !dns.records.length)
      return "启用触发器前请先配置解析域名";
  }
  if (!auth.cookie_ttl.trim()) return "请填写 Cookie 有效期";
  if (!server.listen.trim()) return "请填写监听地址";
  if (!server.timezone.trim()) return "请填写时区";
  if (
    !Number.isFinite(retention.logs_days) ||
    !Number.isFinite(retention.history_days)
  )
    return "请填写日志和历史保留天数";
  return "";
}

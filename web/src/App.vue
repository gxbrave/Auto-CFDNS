<script setup lang="ts">
import {
  ref,
  watch,
  computed,
  onMounted,
  onBeforeUnmount,
  nextTick,
} from "vue";
import {
  Network,
  Clock3,
  Activity,
  Globe2,
  History,
  ScrollText,
  Settings,
  RotateCw,
  LogOut,
  Plus,
  Minus,
  ArrowUp,
  ArrowDown,
  Zap,
  GripVertical,
  CheckCircle,
  CircleAlert,
  PencilLine,
  ChevronDown,
  Trash2,
  Play,
  Lock,
  Server,
  CalendarDays,
  KeyRound,
  ShieldCheck,
  ChevronRight,
} from "lucide-vue-next";
import Sortable from "sortablejs";
import {
  api,
  aliyunLines,
  notify,
  toast,
  params,
  nodeParams,
  ApiError,
  time,
  uid,
  levels,
  intervalParts,
  changeInterval,
} from "./client";
import { missingField, savedProviders } from "./draft";
import LinesInput from "./LinesInput.vue";
import Records from "./Records.vue";
import LiveTask from "./LiveTask.vue";
import NodeCore from "./NodeCore.vue";
import Comparison from "./Comparison.vue";
import { useComparison } from "./compare";
const comparison = useComparison();
const nodeComparison = useComparison();
const live = ref<InstanceType<typeof LiveTask>>();
const tabs = [
  "触发设置",
  "优选设置",
  "解析设置",
  "解析历史",
  "系统日志",
  "系统设置",
];
const icons = [Clock3, Activity, Globe2, History, ScrollText, Settings];
const tips = [
  "按指定时间或固定间隔检查网络质量。",
  "按优先级选择测速地址，筛选可用的 IPv4。",
  "管理 Cloudflare 与阿里云的 A 记录。",
  "查看每次检测、测速和解析变更。",
  "按时间、等级或任务编号查找事件。",
  "配置管理权限、服务运行及数据保留规则。",
];
const tab = ref(0),
  cfg = ref<any>(),
  status = ref<any>(),
  auth = ref<any>(),
  form = ref({ user: "", password: "", current: "", token: "" });
const error = ref(""),
  busy = ref(false),
  restarting = ref(false),
  saveError = ref<ApiError>(),
  editing = ref(false),
  showDetails = ref(false),
  providers = ref(new Map<string, string>()),
  dirty = ref(false),
  lockout = ref(false),
  online = ref(false);
const presets = ref<string[]>([]),
  delays = ref<Record<string, string>>({}),
  testing = ref(""),
  preview = ref<any>({}),
  ipCount = ref(0);
const logEvent = ref<any>();
let rev = "",
  events: EventSource,
  timer = 0,
  seq = 0,
  saving: Promise<void> | null = null;
const days = [1, 2, 3, 4, 5, 6, 7];
const hasNode = ref(false);
const clearNode = ref(false);
const savedProxy = ref<string>();
const nodeReadError = ref("");
let fillingNode = false;
const nodeMode = computed(() => cfg.value?.mode === "node");
const opt = computed(() =>
  nodeMode.value ? cfg.value?.node : cfg.value?.optimization,
);
watch(nodeMode, () => (ipCount.value = 0));
const needsNode = computed(
  () => hasNode.value && !clearNode.value && savedProxy.value === undefined,
);
const nodeRows = computed(() =>
  Math.max(5, Math.min(18, (cfg.value?.node?.proxy ?? "").split("\n").length)),
);
watch([tab, nodeMode], () => {
  if (tab.value === 1 && nodeMode.value && needsNode.value) void loadNode();
});
async function loadNode() {
  nodeReadError.value = "";
  const requestedRev = rev;
  try {
    const data = await api("config/node");
    if (saving) await saving;
    if (!needsNode.value) return;
    if (data.rev !== requestedRev && data.rev !== rev) {
      nodeReadError.value = "配置文件已被其他操作修改，请刷新页面后重试。";
      return;
    }
    savedProxy.value = data.proxy;
    fillingNode = true;
    cfg.value.node.proxy = data.proxy;
    fillingNode = false;
  } catch (e: any) {
    nodeReadError.value = e.message || "读取节点失败";
  }
}
function removeNode() {
  if (!confirm("确认删除已保存的节点并切换到 CFST 优选？重启后生效。")) return;
  clearNode.value = true;
  savedProxy.value = undefined;
  cfg.value.node.proxy = "";
  cfg.value.mode = "cfst";
}
const dns = computed<any[]>(() => cfg.value?.dns.records);
const active = computed(
  () => cfg.value?.triggers.filter((t: any) => t.enabled).length,
);
const progress = computed(() => status.value?.progress);
const missing = computed(() =>
  dirty.value && !editing.value
    ? missingField(cfg.value, providers.value, needsNode.value)
    : "",
);
const detail = computed(
  () =>
    saveError.value?.message ||
    missing.value ||
    (lockout.value
      ? "新的访问限制可能使当前 IP 无法登录，请检查系统设置。"
      : ""),
);
const saveLabel = computed(() => {
  if (saveError.value)
    return saveError.value.status === 400 ? "请检查配置" : "保存失败";
  if (editing.value) return "正在编辑";
  if (missing.value) return "待补全";
  if (dirty.value) return "保存中…";
  if (lockout.value) return "请检查访问限制";
  return status.value?.pending ? "已保存，待重启" : "配置已生效";
});
function scheduleSave() {
  clearTimeout(timer);
  if (dirty.value && !editing.value && !saveError.value)
    timer = window.setTimeout(flush, 500);
}
// Run on bubble so v-model receives the new value before save state re-renders the form.
function startEdit(e: Event) {
  const el = e.target;
  if (
    !(el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement) ||
    el.type === "checkbox" ||
    el.type === "file" ||
    el.closest("form, .interval") ||
    tab.value === 3 ||
    tab.value === 4
  )
    return;
  editing.value = true;
  clearTimeout(timer);
}
function endEdit() {
  if (!editing.value) return;
  editing.value = false;
  scheduleSave();
}
function commitInput(e: KeyboardEvent) {
  if (editing.value && !e.isComposing && e.target instanceof HTMLInputElement)
    e.target.blur();
}
function updateStatus(v: any) {
  if (status.value?.boot && v.boot !== status.value.boot && !dirty.value)
    location.reload();
  status.value = v;
}
async function load() {
  const data = await api("config");
  data.config.triggers ??= [];
  data.config.dns.records ??= [];
  data.config.optimization.custom_ip_ranges ??= [];
  if (data.config.node) data.config.node.custom_ip_ranges ??= [];
  hasNode.value = !!data.hasNode;
  data.config.mode ??= "cfst";
  data.config.auth.allowed_ips ??= [];
  data.config.auth.trusted_proxies ??= [];
  rev = data.rev;
  providers.value = savedProviders(data.config);
  presets.value = data.presets;
  updateStatus(await api("status"));
  cfg.value = data.config;
  form.value = { user: auth.value.user, password: "", current: "", token: "" };
  await nextTick();
  watch(
    cfg,
    () => {
      if (fillingNode) return;
      dirty.value = true;
      seq++;
      saveError.value = undefined;
      showDetails.value = false;
      scheduleSave();
    },
    { deep: true, flush: "sync" },
  );
  subscribe();
}
function subscribe() {
  events?.close();
  events = new EventSource("/api/events");
  events.onopen = () => (online.value = true);
  events.onerror = () => (online.value = false);
  events.onmessage = (e) => {
    const data = JSON.parse(e.data);
    if (data.expired) location.reload();
    if (data.status) updateStatus(data.status);
    if (data.log) logEvent.value = data.log;
  };
}
async function flush() {
  clearTimeout(timer);
  if (saving) {
    await saving;
    if (dirty.value && !saveError.value) await flush();
    return;
  }
  if (!dirty.value || editing.value || missing.value || saveError.value) return;
  const id = seq;
  const submitted = savedProviders(cfg.value);
  saving = (async () => {
    try {
      const submittedProxy = cfg.value.node?.proxy;
      // Keep unchanged node credentials out of unrelated configuration writes.
      const payload =
        submittedProxy && submittedProxy === savedProxy.value
          ? { ...cfg.value, node: { ...cfg.value.node, proxy: "" } }
          : cfg.value;
      const r = await api(
        clearNode.value ? "config?clear_node=1" : "config",
        payload,
        rev,
      );
      hasNode.value = !!r.hasNode;
      if (submittedProxy && !clearNode.value) savedProxy.value = submittedProxy;
      if (seq === id) clearNode.value = false;
      rev = r.rev;
      providers.value = submitted;
      lockout.value = r.lockout;
      if (seq === id) {
        dirty.value = false;
        status.value.pending = true;
        showDetails.value = r.lockout;
      }
    } catch (e: any) {
      if (seq !== id) return;
      saveError.value =
        e instanceof ApiError
          ? e
          : new ApiError(0, "无法连接服务，请检查网络后重试。");
      showDetails.value = saveError.value.status !== 400;
    }
  })();
  await saving;
  saving = null;
}
function retrySave() {
  saveError.value = undefined;
  showDetails.value = false;
  void flush();
}
async function requireSaved() {
  await flush();
  if (!dirty.value) return true;
  showDetails.value = true;
  return false;
}
function guard(e: BeforeUnloadEvent) {
  if (dirty.value) {
    e.preventDefault();
    e.returnValue = "";
  }
}
onMounted(async () => {
  window.addEventListener("beforeunload", guard);
  try {
    auth.value = await api("auth/status");
    if (auth.value.user) await load();
  } catch (e: any) {
    error.value = e.message;
  }
});
onBeforeUnmount(() => {
  events?.close();
  clearTimeout(timer);
  window.removeEventListener("beforeunload", guard);
});
async function login(action: string) {
  if (action === "password") events?.close();
  busy.value = true;
  error.value = "";
  try {
    const r = await api("auth/" + action, form.value);
    if (action === "logout") {
      location.reload();
      return;
    }
    auth.value.user = r.user;
    if (action === "password") {
      notify("账户已更新，其他会话已失效");
      form.value.password = "";
      form.value.current = "";
    } else await load();
  } catch (e: any) {
    if (cfg.value) notify(e.message);
    else error.value = e.message;
  } finally {
    if (action === "password") subscribe();
    busy.value = false;
  }
}
async function restart() {
  if (!(await requireSaved())) return;
  if (
    !confirm(
      "确定立即重启并应用当前配置？所有运行中的任务都会中断，已发出的 DNS 更新可能仍会生效。" +
        (lockout.value ? "新白名单可能禁止当前 IP 访问。" : ""),
    )
  )
    return;
  try {
    restarting.value = true;
    const boot = status.value.boot;
    await api("system/restart", {});
    for (let i = 0; i < 60; i++) {
      await new Promise((res) => setTimeout(res, 1000));
      try {
        if ((await api("status")).boot !== boot) {
          location.reload();
          return;
        }
      } catch {}
    }
    notify("尚未重新连接，请检查服务状态和监听地址");
  } catch (e: any) {
    notify(e.message);
  } finally {
    restarting.value = false;
  }
}
async function run(action: string) {
  if (
    !confirm(
      "将使用当前已生效的配置。优选成功后会更新所有目标并清理多余 A 记录，是否继续？",
    )
  )
    return;
  try {
    await api("tasks/run", { action });
    notify("任务已接受");
  } catch (e: any) {
    notify(e.message);
  }
}
function addRule() {
  cfg.value.triggers.push({
    id: uid(),
    enabled: false,
    type: "weekly",
    time: "03:00:00",
    interval: "6h",
    weekdays: [...days],
    action: "ip_check",
  });
}
function selectDay(t: any, d: number) {
  const s = new Set(t.weekdays);
  if (s.has(d)) s.delete(d);
  else s.add(d);
  t.weekdays = [...s].sort();
}
function move(arr: any[], i: number, j: number) {
  if (j >= 0 && j < arr.length && j !== i)
    arr.splice(j, 0, ...arr.splice(i, 1));
}
let sortable: Sortable | undefined;
function dragList(el: any) {
  if (!el) {
    sortable?.destroy();
    sortable = undefined;
    return;
  }
  if (sortable?.el === el) return;
  sortable = Sortable.create(el, {
    handle: ".grip",
    animation: 160,
    onEnd(e) {
      const { oldIndex: i, newIndex: j } = e;
      if (i === undefined || j === undefined || i === j) return;
      e.item.remove();
      el.insertBefore(e.item, el.children[i] || null);
      move(opt.value.endpoints, i, j);
    },
  });
}
function choose(item: any, v: string) {
  item.kind = v ? "builtin" : "custom";
  item.value = v;
}
async function test(item: any) {
  testing.value = item.id;
  try {
    const data = await api(
      "optimizer/endpoints/" + (item.kind === "custom" ? "test" : "test-all"),
      { url: item.value },
    );
    for (const v of data)
      delays.value[v.url] = v.error ? "不可达" : v.ms.toFixed(1) + " ms";
  } catch (e: any) {
    notify(e.message);
  } finally {
    testing.value = "";
  }
}
async function count() {
  try {
    ipCount.value = (
      await api("optimizer/validate-ips", { ips: opt.value.custom_ip_ranges })
    ).count;
  } catch (e: any) {
    notify(e.message);
  }
}
function addDNS() {
  dns.value.push({
    id: uid(),
    provider: "cloudflare",
    ttl: "auto",
    domains: [],
    api_token: "",
    access_key_id: "",
    access_key_secret: "",
    line: "default",
  });
}
async function inspect(id: string) {
  if (!(await requireSaved())) return;
  preview.value[id] = [];
  try {
    preview.value[id] = await api("dns/preview", { id });
  } catch (e: any) {
    notify(e.message);
    delete preview.value[id];
  }
}
</script>
<template>
  <div
    class="shell"
    v-if="cfg"
    @click="showDetails = false"
    @keydown.esc="showDetails = false"
  >
    <aside>
      <div class="brand">
        <span class="mark"><Network /></span>Auto-CFDNS
      </div>
      <nav>
        <button
          v-for="(t, i) in tabs"
          :key="i"
          :class="{ chosen: tab === i }"
          @click="tab = i"
        >
          <component :is="icons[i]" />{{ t
          }}<ChevronRight v-if="tab === i" class="tail" />
        </button>
      </nav>
      <footer>
        <strong
          ><i :class="{ off: !online }" />{{
            online ? "服务在线" : "连接中"
          }}</strong
        ><small>{{ status.zone }} · {{ status.version }}</small>
      </footer>
    </aside>
    <main>
      <header>
        <span class="muted"><ShieldCheck /> {{ auth.user }}</span>
        <div class="actions">
          <button
            class="save-state"
            :class="{
              problem: saveError,
              attention: detail && !saveError,
              pending: !detail && (dirty || status.pending),
            }"
            :disabled="!detail"
            :aria-expanded="detail ? showDetails : undefined"
            @click.stop="showDetails = !showDetails"
          >
            <CircleAlert v-if="detail" />
            <PencilLine v-else-if="dirty" />
            <CheckCircle v-else />
            <span aria-live="polite">{{ saveLabel }}</span>
            <ChevronDown v-if="detail" />
          </button>
          <Transition name="fade">
            <div
              v-if="detail && showDetails"
              class="save-detail"
              role="status"
              @click.stop
            >
              <strong>{{ saveLabel }}</strong>
              <p>{{ detail }}</p>
              <button
                v-if="saveError && saveError.status !== 400"
                @click="retrySave"
              >
                重试保存
              </button>
              <small v-else-if="dirty"
                >修改暂留在当前页面，补全后自动保存。</small
              >
            </div>
          </Transition>
          <button class="primary" @click="restart" :disabled="restarting">
            <RotateCw :class="{ spin: restarting }" />{{
              restarting ? "正在重启" : "重启服务"
            }}
          </button>
          <button
            aria-label="退出登录"
            title="退出登录"
            @click="login('logout')"
          >
            <LogOut />
          </button>
        </div>
      </header>
      <div
        class="workspace"
        @input="startEdit"
        @focusout="endEdit"
        @keydown.enter="commitInput"
      >
        <div class="heading">
          <div>
            <h1>{{ tabs[tab] }}</h1>
            <p>{{ tips[tab] }}</p>
          </div>
          <div class="actions" v-if="tab === 0">
            <button @click="run('ip_check')">
              <Activity />{{
                status.mode === "node" ? "IP 连通性检测" : "IP 检测"
              }}</button
            ><button class="primary" @click="run('optimize')">
              <Play />直接优选
            </button>
          </div>
        </div>
        <LiveTask
          ref="live"
          :p="status.id ? progress : status.last || progress"
          :active="!!status.id"
          :online="online"
          :zone="status.zone"
        />
        <Transition name="fade" mode="out-in">
          <div :key="tab" class="stack">
            <template v-if="tab === 0">
              <div class="summary">
                <div>
                  <Clock3 /><span
                    >启用规则<b
                      >{{ active }} / {{ cfg.triggers.length }}</b
                    ></span
                  >
                </div>
                <div>
                  <Globe2 /><span
                    >解析域名<b>{{
                      dns.flatMap((d: any) => d.domains).length
                    }}</b></span
                  >
                </div>
                <div>
                  <Server /><span
                    >当前任务<b>{{ progress.Phase || "空闲" }}</b>
                    <button
                      v-if="status.id || status.last?.Outcome"
                      class="plain task-link"
                      @click="live?.show()"
                    >
                      {{ status.id ? "实时详情" : "最近任务" }}
                    </button>
                  </span>
                </div>
              </div>
              <p v-if="status.mode !== 'node' && !status.ping" class="warning">
                当前环境未开放 ICMP 权限，IP 检测不可用。直接优选仍可运行。
              </p>
              <TransitionGroup name="fade">
                <article v-for="(t, i) in cfg.triggers as any[]" :key="t.id">
                  <div class="row">
                    <h3><CalendarDays />规则 {{ i + 1 }}</h3>
                    <div class="actions">
                      <label class="inline"
                        ><input
                          type="checkbox"
                          class="toggle"
                          v-model="t.enabled"
                        />{{ t.enabled ? "启用" : "停用" }}</label
                      ><button
                        class="plain"
                        aria-label="删除规则"
                        @click="cfg.triggers.splice(i, 1)"
                      >
                        <Trash2 />
                      </button>
                    </div>
                  </div>
                  <div class="grid">
                    <label
                      >触发方式<select
                        v-model="t.type"
                        @change="
                          t.time ||= '03:00:00';
                          t.interval ||= '6h';
                        "
                      >
                        <option value="weekly">按周定时</option>
                        <option value="interval">固定间隔</option>
                      </select></label
                    >
                    <label v-if="t.type === 'weekly'"
                      >执行时刻<input type="time" step="1" v-model="t.time"
                    /></label>
                    <div class="field" v-else>
                      间隔时长
                      <div class="interval">
                        <label v-for="(u, j) in ['时', '分', '秒']" :key="j"
                          ><input
                            type="number"
                            min="0"
                            :max="j === 0 ? 8760 : 59"
                            :value="intervalParts(t.interval)[j]"
                            @change="
                              changeInterval(
                                t,
                                j,
                                ($event.target as HTMLInputElement).value,
                              )
                            "
                          />{{ u }}</label
                        >
                      </div>
                    </div>
                    <label
                      >任务类型<select v-model="t.action">
                        <option value="ip_check">
                          {{ nodeMode ? "IP 连通性检测" : "IP 检测" }}
                        </option>
                        <option value="optimize">直接优选</option>
                      </select></label
                    >
                  </div>
                  <div class="field">
                    生效日期
                    <div class="days">
                      <button
                        :class="{ chosen: t.weekdays.length === 7 }"
                        @click="
                          t.weekdays = t.weekdays.length === 7 ? [] : [...days]
                        "
                      >
                        全部</button
                      ><button
                        v-for="d in days"
                        :key="d"
                        :class="{ chosen: t.weekdays.includes(d) }"
                        @click="selectDay(t, d)"
                      >
                        周{{ "一二三四五六日"[d - 1] }}
                      </button>
                    </div>
                  </div>
                  <small
                    >下一次执行 · {{ time(status.next[t.id], status.zone) }}
                    {{
                      t.type === "interval" ? " · 服务启动后重新计时" : ""
                    }}</small
                  >
                </article>
              </TransitionGroup>
              <div class="adder">
                <Clock3 v-if="!cfg.triggers.length" />
                <h3 v-if="!cfg.triggers.length">暂无触发规则</h3>
                <span v-if="!cfg.triggers.length"
                  >添加定时或间隔任务，配置解析域名后即可启用。</span
                >
                <div class="actions">
                  <button @click="addRule"><Plus />添加规则</button
                  ><button
                    title="移除末条规则"
                    :disabled="!cfg.triggers.length"
                    @click="cfg.triggers.pop()"
                  >
                    <Minus />
                  </button>
                </div>
              </div>
            </template>
            <template v-if="tab === 1">
              <article>
                <div class="row">
                  <h3><Activity />优选类型</h3>
                  <small
                    >当前生效 ·
                    {{
                      status.mode === "node" ? "节点优选" : "CFST优选"
                    }}</small
                  >
                </div>
                <div class="mode-picker" role="group" aria-label="优选类型">
                  <button
                    :class="{ chosen: !nodeMode }"
                    :aria-pressed="!nodeMode"
                    @click="cfg.mode = 'cfst'"
                  >
                    <Globe2 />CFST优选
                  </button>
                  <button
                    :class="{ chosen: nodeMode }"
                    :aria-pressed="nodeMode"
                    @click="cfg.mode = 'node'"
                  >
                    <Network />节点优选
                  </button>
                </div>
                <small>{{
                  nodeMode
                    ? "固定一个节点，轮换候选 CF IP。通过节点请求 204 并下载测速，将最快达标的 CF IP 写入解析。"
                    : "使用 CloudflareSpeedTest 直接连接候选 IP 测速。两种模式分别保存配置，重启后切换。"
                }}</small>
              </article>
              <Transition name="fade">
                <div v-if="nodeMode" class="stack">
                  <article>
                    <div class="row">
                      <h3>
                        <Network />测速节点
                        <small v-if="hasNode && !clearNode">已配置</small>
                      </h3>
                      <div class="actions" v-if="hasNode && !clearNode">
                        <button
                          v-if="savedProxy && cfg.node.proxy !== savedProxy"
                          class="plain"
                          @click="cfg.node.proxy = savedProxy"
                        >
                          恢复已保存内容
                        </button>
                        <button class="plain" @click="removeNode">
                          <Trash2 />删除节点
                        </button>
                      </div>
                    </div>
                    <div
                      v-if="needsNode && nodeReadError"
                      class="row"
                      role="alert"
                    >
                      <span class="warm">{{ nodeReadError }}</span><button
                        @click="loadNode"
                      >
                        重新读取
                      </button>
                    </div>
                    <textarea
                      aria-label="测速节点"
                      :rows="nodeRows"
                      v-model="cfg.node.proxy"
                      spellcheck="false"
                      autocomplete="off"
                      autocapitalize="off"
                      :disabled="needsNode"
                      :placeholder="
                        needsNode
                          ? nodeReadError
                            ? '暂时无法读取节点'
                            : '正在读取已保存的节点…'
                          : '粘贴单个 VLESS、VMess、Trojan、SS 链接，或包含一个节点的 proxies YAML'
                      "
                    />
                    <small
                      >直接粘贴原节点即可。测速时自动替换
                      server，保留原端口、TLS
                      和传输参数。此处显示完整凭据，请勿分享截图。</small
                    >
                  </article>
                  <NodeCore />
                </div>
              </Transition>
              <article>
                <div class="row">
                  <h3><Globe2 />测速地址</h3>
                  <button
                    @click="
                      opt.endpoints.push({
                        id: uid(),
                        kind: 'custom',
                        value: '',
                      })
                    "
                  >
                    <Plus />添加地址
                  </button>
                </div>
                <small
                  >拖动调整优先级。点击闪电可批量测试内置地址或单独测试自定义地址。</small
                >
                <div :ref="dragList" class="stack">
                  <div
                    v-for="(item, i) in opt.endpoints as any[]"
                    :key="item.id"
                    class="endpoint"
                  >
                    <GripVertical class="grip" /><span>{{ i + 1 }}</span>
                    <select
                      :value="item.kind === 'custom' ? '' : item.value"
                      @change="
                        choose(item, ($event.target as HTMLSelectElement).value)
                      "
                      :class="{ slim: item.kind === 'custom' }"
                    >
                      <option v-for="url in presets" :key="url" :value="url">
                        {{ delays[url] ? delays[url] + " · " : "" }}{{ url }}
                      </option>
                      <option value="">自定义地址</option>
                    </select>
                    <input
                      v-if="item.kind === 'custom'"
                      v-model="item.value"
                      placeholder="https://…"
                    />
                    <small v-if="item.kind === 'custom'">{{
                      delays[item.value]
                    }}</small>
                    <button
                      aria-label="测试连通性"
                      :disabled="!!testing"
                      @click="test(item)"
                    >
                      <Zap :class="{ spin: testing === item.id }" />
                    </button>
                    <button
                      class="plain"
                      aria-label="上移地址"
                      :disabled="!i"
                      @click="move(opt.endpoints, i, i - 1)"
                    >
                      <ArrowUp />
                    </button>
                    <button
                      class="plain"
                      aria-label="下移地址"
                      :disabled="i === opt.endpoints.length - 1"
                      @click="move(opt.endpoints, i, i + 1)"
                    >
                      <ArrowDown />
                    </button>
                    <button
                      class="plain"
                      aria-label="移除地址"
                      :disabled="opt.endpoints.length === 1"
                      @click="opt.endpoints.splice(i, 1)"
                    >
                      <Trash2 />
                    </button>
                  </div>
                </div>
              </article>
              <Comparison
                :key="cfg.mode"
                :node="nodeMode"
                :test="nodeMode ? nodeComparison : comparison"
                :endpoints="opt.endpoints"
                :active="!!status.id || status.comparing || (nodeMode && dirty)"
              />
              <article>
                <h3><Activity />测速参数</h3>
                <div class="grid">
                  <label
                    v-for="[field, name, unit] in nodeMode
                      ? nodeParams
                      : params"
                    :key="field"
                    >{{ name
                    }}<span class="unit"
                      ><input
                        type="number"
                        min="0"
                        v-model.number="opt[field]"
                      /><span>{{ unit }}</span></span
                    ></label
                  >
                </div>
                <small v-if="nodeMode"
                  >当前 IP 通过节点请求 Google 204 共 5 次，每次限时 5
                  秒。失败率或平均延迟超限时启动优选。候选按 TCP
                  丢包和延迟初筛。每个候选测 3 次
                  204，按最低成功延迟从低到高下载，直至达标数量足够或候选用尽。速度上限
                  0 表示不限。候选不足时仍会使用达标 IP 中最快的一条。</small
                >
                <small v-else
                  >丢包率上限填 20 即 20%，允许等于阈值。即使设为
                  100%，也需要有效响应。</small
                >
              </article>
              <article>
                <div class="row">
                  <h3>自定义 IP 列表</h3>
                  <button @click="count">预估数量</button>
                </div>
                <LinesInput
                  rows="5"
                  v-model="opt.custom_ip_ranges"
                  placeholder="每行一个 IPv4 或 CIDR"
                  @input="ipCount = 0"
                />
                <small
                  >与内置列表合并去重。CIDR 随机抽样，单 IP 全部保留。{{
                    ipCount ? "本轮预估 " + ipCount + " 个候选" : ""
                  }}</small
                >
              </article>
            </template>
            <template v-if="tab === 2">
              <p class="warning">
                优选后，每个目标仅保留一条最佳 A 记录。同名同线路的其他 A
                记录将被删除。Cloudflare 始终关闭代理。
              </p>
              <TransitionGroup name="fade">
                <article v-for="(d, i) in dns" :key="d.id">
                  <div class="row">
                    <h3>
                      <Globe2 />解析 {{ i + 1
                      }}<small v-if="i === 0">首个域名用于 IP 检测</small>
                    </h3>
                    <div class="actions">
                      <button
                        :disabled="!i"
                        title="上移"
                        @click="move(dns, i, i - 1)"
                      >
                        <ArrowUp /></button
                      ><button
                        :disabled="i === dns.length - 1"
                        title="下移"
                        @click="move(dns, i, i + 1)"
                      >
                        <ArrowDown /></button
                      ><button
                        aria-label="删除解析卡片"
                        @click="dns.splice(i, 1)"
                      >
                        <Trash2 />
                      </button>
                    </div>
                  </div>
                  <div class="grid">
                    <label
                      >服务商<select
                        v-model="d.provider"
                        @change="
                          d.api_token = '';
                          d.access_key_id = '';
                          d.access_key_secret = '';
                          d.line = 'default';
                        "
                      >
                        <option value="cloudflare">Cloudflare</option>
                        <option value="aliyun">阿里云</option>
                      </select></label
                    >
                    <label
                      >TTL · 秒<input
                        v-model="d.ttl"
                        list="ttls"
                        placeholder="auto"
                    /></label>
                    <label v-if="d.provider === 'aliyun'"
                      >解析线路
                      <select v-model="d.line">
                        <option
                          v-for="[code, label] in aliyunLines"
                          :key="code"
                          :value="code"
                        >
                          {{ label }}
                        </option>
                        <option
                          v-if="d.line && !aliyunLines.has(d.line)"
                          :value="d.line"
                        >
                          已有线路 · {{ d.line }}
                        </option>
                      </select>
                    </label>
                    <label v-if="d.provider === 'cloudflare'"
                      >API Token<input
                        type="password"
                        v-model="d.api_token"
                        autocomplete="new-password"
                        :placeholder="
                          providers.get(d.id) === d.provider
                            ? '已配置，留空保留'
                            : '请填写'
                        "
                    /></label>
                    <template v-else
                      ><label
                        >AccessKey ID<input
                          type="password"
                          v-model="d.access_key_id"
                          :placeholder="
                            providers.get(d.id) === d.provider
                              ? '已配置，留空保留'
                              : '请填写'
                          " /></label
                      ><label
                        >AccessKey Secret<input
                          type="password"
                          v-model="d.access_key_secret"
                          :placeholder="
                            providers.get(d.id) === d.provider
                              ? '已配置，留空保留'
                              : '请填写'
                          " /></label
                    ></template>
                  </div>
                  <label
                    >解析域名<LinesInput
                      rows="3"
                      v-model="d.domains"
                      placeholder="每行一个完整域名"
                    />
                  </label>
                  <button @click="inspect(d.id)">只读预检</button>
                  <template v-if="preview[d.id]"
                    ><small v-if="!preview[d.id].length">查询中…</small
                    ><small v-for="p in preview[d.id]" :key="p.Domain"
                      >{{ p.Domain }} ·
                      {{
                        p.Error ||
                        p.Before.map((r: any) => r.content).join("、") ||
                        "暂无 A 记录"
                      }}</small
                    ></template
                  >
                </article>
              </TransitionGroup>
              <datalist id="ttls">
                <option value="auto">自动</option>
                <option value="60" />
                <option value="300" />
                <option value="600" />
              </datalist>
              <button class="adder" @click="addDNS">
                <Plus />添加解析卡片
              </button>
            </template>
            <Records
              v-if="tab === 3 || tab === 4"
              :logs="tab === 4"
              :zone="status.zone"
              :event="logEvent"
              :cfg="cfg"
            />
            <template v-if="tab === 5">
              <article>
                <h3><KeyRound />管理员账户</h3>
                <form @submit.prevent="login('password')" class="stack">
                  <div class="grid">
                    <label
                      >用户名<input
                        required
                        v-model="form.user"
                        autocomplete="username" /></label
                    ><label
                      >当前密码<input
                        type="password"
                        autocomplete="current-password"
                        required
                        v-model="form.current" /></label
                    ><label
                      >新密码<input
                        type="password"
                        required
                        minlength="10"
                        autocomplete="new-password"
                        v-model="form.password"
                    /></label>
                  </div>
                  <button :disabled="busy">更新账户并撤销旧会话</button>
                </form>
              </article>
              <article>
                <h3><Lock />访问控制</h3>
                <div class="grid">
                  <label
                    >Cookie 有效期<input
                      v-model="cfg.auth.cookie_ttl"
                      placeholder="168h" /></label
                  ><label>监听地址<input v-model="cfg.server.listen" /></label
                  ><label>时区<input v-model="cfg.server.timezone" /></label>
                </div>
                <label
                  >允许访问的 IP<LinesInput
                    rows="3"
                    v-model="cfg.auth.allowed_ips"
                    placeholder="每行一个 IPv4 或 CIDR，留空表示不限制"
                  />
                </label>
                <label
                  >可信代理<LinesInput
                    rows="2"
                    v-model="cfg.auth.trusted_proxies"
                    placeholder="仅信任这些反向代理提供的转发头"
                  />
                </label>
              </article>
              <article>
                <h3><Server />数据保留</h3>
                <div class="grid">
                  <label
                    >日志级别<select v-model="cfg.logging.level">
                      <option v-for="l in levels" :key="l" :value="l">
                        {{ l.toUpperCase() }}
                      </option>
                    </select></label
                  ><label
                    >日志保留天数<input
                      type="number"
                      v-model.number="cfg.retention.logs_days" /></label
                  ><label
                    >历史保留天数<input
                      type="number"
                      v-model.number="cfg.retention.history_days"
                  /></label>
                </div>
                <small>Auto-CFDNS {{ status.version }}</small>
              </article>
            </template>
          </div>
        </Transition>
      </div>
    </main>
  </div>
  <div v-else class="login">
    <form
      v-if="auth"
      class="access"
      @submit.prevent="login(auth.setup ? 'setup' : 'login')"
    >
      <div class="brand">
        <span class="mark"><Network /></span>Auto-CFDNS
      </div>
      <h1>{{ auth.setup ? "设置管理员账户" : "登录管理台" }}</h1>
      <p>
        {{
          auth.setup
            ? "首次使用，请创建管理员账户和密码。"
            : "管理定时优选和 DNS 解析。"
        }}
      </p>
      <label v-if="auth.token"
        >初始化码<input
          v-model="form.token"
          required
          placeholder="读取数据目录下的 setup-token"
      /></label>
      <label
        >管理员账户<input
          autocomplete="username"
          required
          v-model="form.user"
          autofocus
      /></label>
      <label
        >密码<input
          type="password"
          required
          :minlength="auth.setup ? 10 : 1"
          :placeholder="auth.setup ? '至少 10 位字符' : ''"
          v-model="form.password"
          :autocomplete="auth.setup ? 'new-password' : 'current-password'"
      /></label>
      <p v-if="error" class="warning">{{ error }}</p>
      <button class="primary" :disabled="busy">
        {{ busy ? "请稍候…" : auth.setup ? "创建账户并登录" : "登录"
        }}<ChevronRight />
      </button>
    </form>
    <p v-else>{{ error || "正在连接服务…" }}</p>
  </div>
  <Transition name="fade"
    ><div class="toast" role="status" v-if="toast">
      <CheckCircle />{{ toast }}
    </div></Transition
  >
</template>

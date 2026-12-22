<script setup lang="ts">
import { computed, watch, ref, shallowRef, onBeforeUnmount } from "vue";
import { ArrowDown, ArrowUp, ArrowUpDown, Copy, Check } from "lucide-vue-next";
import { api, copy } from "./client";
const props = defineProps<{
  attempt: string;
  count: number;
  best: string;
  minimum: number;
  maximum?: number;
  node?: boolean;
  downloaded?: number;
  active?: boolean;
  currentIp?: string;
  zone: string;
  run?: string;
  paused?: boolean;
}>();
type Row = {
  IP: string;
  Speed: number;
  NodeLatency?: number;
  NodeSamples?: number[];
  ProbeOnly?: boolean;
  Source?: string;
  Latency: number;
  Loss: number;
  Completed: number;
  Sent: number;
  Received: number;
  Colo: string;
};
const columns = computed(() => [
  ["IP", "IP 地址"],
  ["Speed", "最终速度"],
  ["Latency", props.node ? "TCP 延迟" : "延迟"],
  ["Loss", "丢包"],
  ["Status", "结果"],
  ["Completed", "完成时间"],
  ...(props.node ? [["NodeLatency", "节点 204"]] : []),
]);
const sort = ref(props.run ? "Speed" : "Completed"),
  desc = ref(true);
const clock = computed(
  () =>
    new Intl.DateTimeFormat("zh-CN", {
      timeZone: props.zone,
      hourCycle: "h23",
      hour: "2-digit",
      minute: "2-digit",
      second: "2-digit",
    }),
);
const date = computed(
  () =>
    new Intl.DateTimeFormat("zh-CN", {
      timeZone: props.zone,
      year: "numeric",
      month: "2-digit",
      day: "2-digit",
    }),
);
const viewport = ref<HTMLElement>();
const mobile = window.matchMedia("(max-width: 600px)");
const height = ref(mobile.matches ? 78 : 42);
const top = ref(0);
function reset() {
  top.value = 0;
  if (viewport.value) viewport.value.scrollTop = 0;
}
function resize() {
  height.value = mobile.matches ? 78 : 42;
  reset();
}
mobile.addEventListener("change", resize);
onBeforeUnmount(() => mobile.removeEventListener("change", resize));
const offset = computed(() =>
  Math.max(0, Math.floor(top.value / height.value / 32) * 32 - 20),
);
const rows = shallowRef<Row[]>([]),
  start = ref(0),
  retry = ref(0),
  error = ref("");
function orderBy(key: string) {
  desc.value =
    sort.value === key
      ? !desc.value
      : !["IP", "Latency", "NodeLatency", "Loss"].includes(key);
  sort.value = key;
  reset();
}
const sorted = computed(() => sort.value + (desc.value ? "-" : "+"));
watch([() => props.attempt, sorted], () => {
  rows.value = [];
  start.value = 0;
  reset();
});
watch(
  [
    () => props.attempt,
    () => props.count,
    offset,
    sorted,
    retry,
    () => props.best,
    () => props.downloaded,
  ],
  async ([attempt, count, from], _, onCleanup) => {
    if (!count || !attempt || from >= count) return;
    const abort = new AbortController();
    onCleanup(() => abort.abort());
    error.value = "";
    const query = new URLSearchParams({
      attempt,
      run: props.run || "",
      end: String(count),
      offset: String(from),
      sort: sort.value,
      desc: desc.value ? "1" : "0",
      paused: props.paused ? "1" : "0",
      best: props.best || "",
    });
    if (props.downloaded !== undefined)
      query.set("downloaded", String(props.downloaded));
    try {
      const data = await api(
        "tasks/downloads?" + query,
        undefined,
        undefined,
        abort.signal,
      );
      if (abort.signal.aborted) return;
      start.value = from;
      rows.value = data.rows;
    } catch (e: any) {
      if (!abort.signal.aborted) error.value = e.message;
    }
  },
  { immediate: true },
);
const copied = ref("");
async function copyIP(ip: string) {
  if (await copy(ip)) {
    copied.value = ip;
    setTimeout(() => {
      if (copied.value === ip) copied.value = "";
    }, 1400);
  }
}
function verdict(row: Row) {
  if (props.node && !row.NodeLatency) return "204 失败";
  if (row.ProbeOnly && props.currentIp === row.IP) return "测速中";
  if (row.ProbeOnly) return props.active ? "待测速" : "未测速";
  if (props.maximum && row.Speed > props.maximum) return "高于上限";
  if (!row.Speed) return "无有效速度";
  if (row.Speed < props.minimum) return "低于下限";
  return row.IP === props.best ? "最佳" : "达标";
}
</script>
<template>
  <div class="results">
    <div class="sort-mobile">
      <label
        >排序<select
          :value="sort"
          @change="orderBy(($event.target as HTMLSelectElement).value)"
        >
          <option v-for="[key, name] in columns" :key="key" :value="key">
            {{ name }}
          </option>
        </select></label
      >
      <button @click="orderBy(sort)">
        <component :is="desc ? ArrowDown : ArrowUp" />{{
          desc ? "降序" : "升序"
        }}
      </button>
    </div>
    <p v-if="error">{{ error }} <button @click="retry++">重试</button></p>
    <div
      ref="viewport"
      class="results-scroll"
      tabindex="0"
      @scroll="top = ($event.target as HTMLElement).scrollTop"
    >
      <table :aria-rowcount="count + 1" :style="{ '--row': height + 'px' }">
        <thead>
          <tr>
            <th
              v-for="[key, name] in columns"
              :key="key"
              :aria-sort="
                sort === key ? (desc ? 'descending' : 'ascending') : 'none'
              "
            >
              <button class="plain" @click="orderBy(key)">
                {{ name
                }}<component
                  :is="sort !== key ? ArrowUpDown : desc ? ArrowDown : ArrowUp"
                />
              </button>
            </th>
            <th v-if="run">收 / 发</th>
            <th v-if="run && !node">地区</th>
          </tr>
        </thead>
        <tbody>
          <tr
            v-if="start"
            aria-hidden="true"
            class="spacer"
            :style="{ height: start * height + 'px' }"
          ></tr>
          <tr
            class="entry"
            v-for="(r, i) in rows"
            :key="r.IP"
            :aria-rowindex="start + i + 2"
          >
            <td>
              <button class="plain" @click="copyIP(r.IP)">
                {{ r.IP }}<Check v-if="copied === r.IP" /><Copy v-else />
              </button>
            </td>
            <td v-if="r.ProbeOnly">—</td>
            <td v-else :title="r.Source">
              <b>{{ r.Speed.toFixed(2) }}</b> MB/s
            </td>
            <td>{{ r.Latency.toFixed(2) }} ms</td>
            <td>{{ r.Loss }}%</td>
            <td
              :class="
                r.ProbeOnly && r.NodeLatency
                  ? ''
                  : r.Speed > 0 &&
                      r.Speed >= minimum &&
                      (!maximum || r.Speed <= maximum)
                    ? 'info'
                    : 'warm'
              "
            >
              {{ verdict(r) }}
            </td>
            <td :title="date.format(r.Completed) + ' · ' + zone">
              {{ clock.format(r.Completed) }}
            </td>
            <td
              v-if="node"
              :title="
                r.NodeSamples?.map((ms) =>
                  ms > 0 ? ms.toFixed(2) + ' ms' : '失败',
                ).join(' / ')
              "
            >
              <span class="only-mobile">204 </span
              >{{ r.NodeLatency ? r.NodeLatency.toFixed(2) + " ms" : "—" }}
            </td>
            <td v-if="run">{{ r.Received }} / {{ r.Sent }}</td>
            <td v-if="run && !node">{{ r.Colo || "—" }}</td>
          </tr>
          <tr
            v-if="count > start + rows.length"
            class="spacer"
            aria-hidden="true"
            :style="{ height: (count - start - rows.length) * height + 'px' }"
          ></tr>
        </tbody>
      </table>
    </div>
  </div>
</template>
<style scoped>
.results {
  min-width: 0;
  font-variant-numeric: tabular-nums;
}
.results-scroll {
  overflow: auto;
  max-height: min(42dvh, 520px);
  overscroll-behavior: contain;
  overflow-anchor: none;
}
table {
  border-collapse: separate;
  border-spacing: 0;
}
th {
  position: sticky;
  top: 0;
  z-index: 1;
  color: var(--muted);
  font-weight: 500;
  background: #f4f7fa;
}
td,
th {
  padding: 0 8px;
  height: var(--row);
}
button.plain {
  padding: 4px 0;
  color: inherit;
  gap: 4px;
  font-weight: 500;
}
button.plain svg {
  width: 13px;
  height: 13px;
}
th[aria-sort]:not([aria-sort="none"]) button {
  color: var(--teal);
  font-weight: 650;
}
.entry:hover {
  background: #f6fafb;
}
.sort-mobile {
  display: none;
}
.only-mobile {
  display: none;
}
@media (max-width: 600px) {
  .only-mobile {
    display: inline;
  }
  .sort-mobile,
  .sort-mobile label {
    display: flex;
    align-items: center;
    flex-direction: row;
    gap: 8px;
    white-space: nowrap;
  }
  .sort-mobile {
    justify-content: space-between;
    margin-bottom: 6px;
  }
  .sort-mobile select,
  .sort-mobile button {
    height: 34px;
    padding: 5px 8px;
    font-size: 13px;
  }
  table,
  tbody,
  .spacer {
    display: block;
  }
  thead {
    display: none;
  }
  .entry {
    display: grid;
    grid-template-columns: 1fr auto auto;
    gap: 0 6px;
    align-items: center;
    height: var(--row);
    border-bottom: 1px solid var(--line);
    padding: 4px 0;
  }
  td {
    height: auto;
    border: 0;
    font-size: 12px;
    line-height: 16px;
    padding: 0;
    color: var(--muted);
  }
  td:first-child {
    grid-column: 1/3;
    color: inherit;
  }
  td:nth-child(2) {
    text-align: right;
    color: inherit;
    font-size: 13px;
  }
  td:nth-child(3)::before {
    content: "延迟 ";
  }
  td:nth-child(4)::before {
    content: "丢包 ";
  }
  td:nth-child(5) {
    text-align: right;
  }
  td:nth-child(6)::before {
    content: "完成 ";
  }
  td:nth-child(8) {
    text-align: right;
  }
}
</style>

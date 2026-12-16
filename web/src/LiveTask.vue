<script setup lang="ts">
import { computed, ref, watch } from "vue";
import {
  Activity,
  ChevronRight,
  Copy,
  X,
  Trophy,
  Check,
  Radio,
} from "lucide-vue-next";
import { api, copy, statuses } from "./client";

type Sample = { IP: string; Speed: number; Latency: number; Loss: number };
type Progress = {
  Attempt: string;
  Phase: string;
  Host: string;
  Best: string;
  Outcome: string;
  Current: Sample;
  Leader: Sample;
  Samples: number[] | null;
  Downloaded: number;
  Target: number;
  Passed: number;
  Minimum: number;
  Total: number;
  Done: number;
  Timeout: number;
  Qualified: number;
};
const props = defineProps<{ p: Progress; active: boolean; online: boolean }>();
const panel = ref<HTMLDialogElement>();
const open = ref(false);
function show() {
  panel.value?.showModal();
  open.value = true;
}
defineExpose({ show });
const rate = computed(() =>
  props.online && props.p.Samples?.length
    ? props.p.Current.Speed.toFixed(2)
    : "—",
);
const points = computed(() => {
  const values = props.p.Samples || [];
  const max = Math.max(...values, 0.01);
  return values
    .map(
      (v, i) =>
        `${(i * 320) / Math.max(1, values.length - 1)},${66 - (62 * v) / max}`,
    )
    .join(" ");
});
const page = ref<{ rows: Sample[]; end: number }>({ rows: [], end: 0 });
const cursor = ref(0);
const retry = ref(0);
const loadError = ref("");
const end = computed(() => cursor.value || props.p.Downloaded);
watch(
  () => props.p.Attempt,
  () => {
    cursor.value = 0;
    page.value = { rows: [], end: 0 };
  },
);
watch(
  [open, () => props.p.Attempt, end, retry],
  async ([visible, attempt, to], _, onCleanup) => {
    let stale = false;
    onCleanup(() => {
      stale = true;
    });
    loadError.value = "";
    if (!visible || !attempt || !to) return;
    try {
      const data = await api(
        `tasks/downloads?attempt=${encodeURIComponent(attempt)}&end=${to}`,
      );
      if (!stale) page.value = data;
    } catch (e: any) {
      if (!stale) loadError.value = e.message;
    }
  },
);
const copied = ref("");
async function copyIP(ip: string) {
  if (await copy(ip)) {
    copied.value = ip;
    window.setTimeout(() => {
      if (copied.value === ip) copied.value = "";
    }, 1500);
  }
}
function verdict(row: Sample) {
  if (row.IP === props.p.Best) return "最佳";
  if (!row.Speed) return "无有效速度";
  return row.Speed < props.p.Minimum ? "低于下限" : "达标";
}
</script>

<template>
  <button
    class="live-pill"
    v-if="active && !open"
    @click="show"
    aria-label="查看实时任务"
  >
    <Activity />
    <template v-if="!online">正在重连…</template>
    <template v-else-if="p.Current.IP"
      >{{ p.Current.IP }} <strong>{{ rate }} MB/s</strong></template
    >
    <template v-else
      >{{ p.Phase }}
      <strong v-if="p.Phase === '延迟检测'"
        >{{ p.Done }} / {{ p.Total }}</strong
      ></template
    >
    <ChevronRight />
  </button>
  <dialog
    class="live-panel"
    ref="panel"
    aria-labelledby="live-title"
    @close="open = false"
    @click.self="panel?.close()"
  >
    <div class="live-body">
      <div class="row">
        <h3 id="live-title"><Radio />{{ active ? "实时任务" : "最近任务" }}</h3>
        <button aria-label="关闭任务详情" class="plain" @click="panel?.close()">
          <X />
        </button>
      </div>
      <div class="live-summary">
        <div class="row">
          <b>{{
            !online && active
              ? "连接中断，等待更新"
              : p.Outcome
                ? statuses[p.Outcome]
                : p.Phase
          }}</b>
          <small>{{ p.Host }}</small>
        </div>
        <div v-if="p.Current.IP" class="meter">
          <div>
            <button class="plain ip" @click="copyIP(p.Current.IP)">
              {{ p.Current.IP }}<Check v-if="copied === p.Current.IP" /><Copy
                v-else
              />
            </button>
            <div class="rate">{{ rate }} <small>MB/s</small></div>
            <small
              >延迟 {{ p.Current.Latency.toFixed(2) }} ms · 丢包
              {{ p.Current.Loss }}%</small
            >
          </div>
          <div class="chart">
            <svg
              viewBox="0 0 320 72"
              preserveAspectRatio="none"
              role="img"
              aria-label="当前 IP 实时速度曲线"
            >
              <defs>
                <linearGradient id="speed-fill" x1="0" x2="0" y1="0" y2="1">
                  <stop stop-color="#36ddc0" stop-opacity=".4" />
                  <stop offset="1" stop-color="#36ddc0" stop-opacity="0" />
                </linearGradient>
              </defs>
              <path
                d="M0 10H320M0 38H320M0 66H320"
                stroke="#ffffff26"
                stroke-dasharray="3 4"
              />
              <template v-if="(p.Samples?.length || 0) > 1">
                <polygon
                  :points="'0,72 ' + points + ' 320,72'"
                  fill="url(#speed-fill)"
                />
                <polyline
                  :points="points"
                  stroke="#56e7ca"
                  fill="none"
                  stroke-width="2"
                  stroke-linejoin="round"
                  vector-effect="non-scaling-stroke"
                />
              </template>
            </svg>
            <small>实时速度 · 每 0.5 秒采样</small>
          </div>
        </div>
        <template v-if="p.Total">
          <progress :value="p.Done" :max="p.Total" aria-label="延迟检测进度" />
          <div class="row metrics">
            <span>延迟检测 {{ p.Done }} / {{ p.Total }}</span>
            <span>超时 {{ p.Timeout }}</span>
            <span v-if="p.Done === p.Total">合格 {{ p.Qualified }}</span>
          </div>
        </template>
      </div>
      <div class="leader" v-if="p.Leader.IP">
        <Trophy />{{ p.Best ? "最佳 IP" : "暂时领先" }}
        <button class="plain ip" @click="copyIP(p.Best || p.Leader.IP)">
          {{ p.Best || p.Leader.IP
          }}<Check v-if="copied === (p.Best || p.Leader.IP)" /><Copy v-else />
        </button>
        <strong>{{ p.Leader.Speed.toFixed(2) }} MB/s</strong>
      </div>
      <template v-if="p.Attempt">
        <div class="row">
          <h3>已测速 {{ p.Downloaded }}</h3>
          <small
            >达标 {{ p.Passed }} / {{ p.Target }} · 下限
            {{ p.Minimum }} MB/s</small
          >
        </div>
        <p v-if="loadError">
          {{ loadError }} <button @click="retry++">重试</button>
        </p>
        <div v-else-if="page.rows.length" class="scroll">
          <table>
            <thead>
              <tr>
                <th>IP 地址</th>
                <th>最终速度</th>
                <th>延迟</th>
                <th>丢包</th>
                <th>结果</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="r in page.rows" :key="r.IP">
                <td>
                  <button class="plain ip" @click="copyIP(r.IP)">
                    {{ r.IP }}<Check v-if="copied === r.IP" /><Copy v-else />
                  </button>
                </td>
                <td>
                  <b>{{ r.Speed.toFixed(2) }}</b> MB/s
                </td>
                <td>{{ r.Latency.toFixed(2) }} ms</td>
                <td>{{ r.Loss }}%</td>
                <td
                  :class="r.Speed > 0 && r.Speed >= p.Minimum ? 'info' : 'warm'"
                >
                  {{ verdict(r) }}
                </td>
              </tr>
            </tbody>
          </table>
        </div>
        <p v-else>
          {{
            active
              ? "每个 IP 下载测速结束后，结果会按完成时间列在这里。"
              : "本轮没有完成下载测速的 IP。"
          }}
        </p>
        <div class="row" v-if="p.Downloaded > 25">
          <small
            >第 {{ page.end - page.rows.length + 1 }}–{{ page.end }} 条</small
          >
          <div class="actions">
            <button :disabled="!cursor" @click="cursor = 0">最新</button>
            <button
              :disabled="!cursor"
              @click="
                cursor = page.end + 25 >= p.Downloaded ? 0 : page.end + 25
              "
            >
              较新
            </button>
            <button :disabled="page.end <= 25" @click="cursor = page.end - 25">
              较早
            </button>
          </div>
        </div>
        <small
          >列表按完成时间倒序显示。最终速度由测速引擎计算，优选结果以解析历史为准。</small
        >
      </template>
    </div>
  </dialog>
</template>

<style scoped>
.live-pill {
  position: fixed;
  right: 22px;
  bottom: 20px;
  z-index: 22;
  background: #102c38;
  color: white;
  border: 1px solid #29656a;
  padding: 13px 17px;
  border-radius: 24px;
  box-shadow: 0 6px 20px #08223330;
  max-width: calc(100vw - 24px);
  white-space: normal;
  overflow-wrap: anywhere;
  font-variant-numeric: tabular-nums;
}
.live-pill strong,
.live-pill svg:first-child {
  color: #75efd3;
}
.live-pill:hover {
  color: white;
  background: #1a414f;
}
.live-panel {
  border: 0;
  border-radius: 20px;
  width: min(700px, 96vw);
  padding: 0;
  max-width: none;
  max-height: 90dvh;
  color: inherit;
  font-variant-numeric: tabular-nums;
  box-shadow: 0 24px 90px #00192130;
  overscroll-behavior: contain;
}
.live-panel[open] {
  animation: reveal 0.2s ease-out;
}
.live-panel::backdrop {
  background: #071d2990;
  backdrop-filter: blur(3px);
}
@keyframes reveal {
  from {
    opacity: 0;
    translate: 0 10px;
  }
}
.live-body {
  padding: 22px 26px;
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 16px;
}
.live-summary {
  background: linear-gradient(120deg, #102c38, #124c50);
  border-radius: 15px;
  padding: 18px 20px;
  color: white;
  overflow-wrap: anywhere;
}
.live-summary small,
.metrics {
  color: #b9d8db;
  font-size: 12px;
}
.meter {
  display: grid;
  grid-template-columns: 1fr 1.1fr;
  gap: 16px;
  align-items: end;
  margin: 22px 0 4px;
}
.rate {
  font-weight: 650;
  font-size: 32px;
  color: #75efd3;
  margin: 4px 0;
}
.rate small {
  color: inherit;
  font-weight: 500;
}
.chart {
  text-align: right;
}
.chart svg {
  width: 100%;
  height: 72px;
}
progress {
  margin: 17px 0 8px;
  width: 100%;
  height: 6px;
  accent-color: #56e7ca;
  display: block;
}
progress::-webkit-progress-bar {
  background: #335d65;
  border-radius: 6px;
}
progress::-webkit-progress-value {
  background: #56e7ca;
  border-radius: 6px;
  transition: width 0.4s;
}
.leader {
  display: flex;
  align-items: center;
  gap: 9px;
  flex-wrap: wrap;
  color: #076555;
  padding: 12px;
  background: #eaf8f5;
  border-radius: 11px;
  font-size: 13px;
}
.leader strong {
  margin-left: auto;
}
button.ip {
  padding: 2px;
  color: inherit;
  font-size: inherit;
}
button.ip:hover {
  color: var(--teal);
}
.ip svg {
  width: 14px;
  height: 14px;
}
.scroll {
  max-height: 38dvh;
}
th {
  position: sticky;
  top: 0;
  z-index: 1;
  background: #f4f7fa;
  font-weight: 500;
  color: var(--muted);
}
@media (max-width: 600px) {
  .live-pill {
    right: 12px;
    bottom: 12px;
  }
  .live-body {
    padding: 14px;
    gap: 12px;
  }
  .live-summary {
    padding: 14px;
  }
  .meter {
    grid-template-columns: 1fr;
    gap: 5px;
    margin-top: 15px;
  }
  .chart svg {
    height: 45px;
  }
  .rate {
    font-size: 26px;
  }
  .metrics {
    gap: 5px;
    font-size: 11px;
  }
  .leader {
    gap: 5px;
  }
  table,
  tbody {
    display: block;
  }
  thead {
    display: none;
  }
  tr {
    display: grid;
    grid-template-columns: 1fr auto auto;
    gap: 4px 10px;
    padding: 9px 0;
    border-bottom: 1px solid var(--line);
  }
  td {
    padding: 0;
    border: none;
    font-size: 12px;
    color: var(--muted);
  }
  td:first-child {
    grid-column: 1 / 3;
    color: inherit;
    font-size: 14px;
  }
  td:nth-child(2) {
    text-align: right;
    color: inherit;
    font-size: 14px;
  }
  td:nth-child(3)::before {
    content: "延迟 ";
  }
  td:nth-child(4)::before {
    content: "丢包 ";
  }
  td:last-child {
    text-align: right;
  }
}
</style>

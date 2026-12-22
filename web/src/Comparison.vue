<script setup lang="ts">
import { computed } from "vue";
import { Gauge, Download, Square, LoaderCircle } from "lucide-vue-next";
import type { useComparison } from "./compare";
const props = defineProps<{
  test: ReturnType<typeof useComparison>;
  endpoints: { value: string }[];
  active: boolean;
  node?: boolean;
}>();
const s = props.test.state;
const peak = computed(() =>
  s.items.reduce((value, item) => Math.max(value, item.Speed || 0), 0),
);
function label(url: string) {
  try {
    const u = new URL(url);
    return u.host + u.pathname;
  } catch {
    return "地址无效";
  }
}
</script>
<template>
  <article>
    <div class="row">
      <h3><Gauge />{{ node ? "节点单 IP 下载测速" : "单 IP 下载测速" }}</h3>
      <small v-if="s.items.length"
        >{{ s.startedIP }} · {{ s.done }} / {{ s.items.length
        }}{{
          s.items[0]?.NodeLatency
            ? " · 204 " + s.items[0].NodeLatency.toFixed(2) + " ms"
            : ""
        }}</small
      >
    </div>
    <form class="filters" @submit.prevent="test.start(endpoints, node)">
      <label
        >测试 IP<input
          v-model.trim="s.ip"
          placeholder="输入公网 IPv4"
          :disabled="s.running"
          required
          autocomplete="off"
      /></label>
      <label
        >每个地址测速时间（秒）<input
          type="number"
          min="1"
          max="3600"
          step="1"
          v-model.number="s.seconds"
          required
          :disabled="s.running"
      /></label>
      <button v-if="s.running" type="button" @click="test.stop">
        <Square />停止测速
      </button>
      <button v-else type="submit" class="primary" :disabled="active">
        <Download />下载测速
      </button>
    </form>
    <small
      >{{
        node
          ? "使用已保存的节点和指定 IP，先验证 204 再依次下载。无需重启。"
          : "从服务器按上方顺序逐个下载，统计实际平均速度。"
      }}测速会消耗流量，期间跳过定时任务，不会更新解析。</small
    >
    <p v-if="s.message" class="warm" role="status">{{ s.message }}</p>
    <div v-for="(item, i) of s.items" :key="i" class="comparison">
      <span class="num">{{ i + 1 }}</span>
      <div class="address">
        <span :title="label(item.url)">{{ label(item.url) }}</span>
        <div class="track">
          <div
            :style="{
              width: peak ? (100 * (item.Speed || 0)) / peak + '%' : '0%',
            }"
          ></div>
        </div>
      </div>
      <div class="reading">
        <span v-if="item.Error" class="warm">{{ item.Error }}</span>
        <template v-else-if="item.Speed !== undefined">
          <strong :class="{ info: item.Speed === peak }"
            >{{ item.Speed.toFixed(2) }} MB/s</strong
          >
          <small
            >{{ ((item.Bytes || 0) / 1048576).toFixed(2) }} MB ·
            {{ item.Elapsed?.toFixed(2) }} 秒</small
          >
        </template>
        <b v-else-if="s.running && s.done === i" class="info"
          ><LoaderCircle class="spin" />测速中</b
        >
        <small v-else>{{ s.running ? "排队中" : "未测试" }}</small>
      </div>
    </div>
  </article>
</template>
<style scoped>
.comparison {
  display: grid;
  grid-template-columns: 24px minmax(0, 1fr) minmax(154px, auto);
  gap: 12px;
  align-items: center;
  font-variant-numeric: tabular-nums;
  font-size: 13px;
}
.num {
  display: grid;
  place-items: center;
  height: 24px;
  border-radius: 7px;
  background: #e6f6f2;
  color: var(--teal);
}
.address span {
  display: block;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.track {
  height: 5px;
  background: #edf2f6;
  border-radius: 5px;
  margin-top: 8px;
}
.track div {
  background: #18af94;
  height: 100%;
  border-radius: inherit;
  transition: width 0.25s;
}
.reading {
  display: grid;
  justify-items: end;
  gap: 4px;
}
.reading b {
  display: flex;
  align-items: center;
  gap: 6px;
}
.reading small {
  font-size: 12px;
}
@media (max-width: 600px) {
  .comparison {
    grid-template-columns: 24px minmax(0, 1fr);
    gap: 7px;
  }
  .reading {
    grid-column: 2;
    display: flex;
    justify-content: space-between;
    flex-wrap: wrap;
  }
}
</style>

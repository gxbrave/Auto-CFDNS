<script setup lang="ts">
import { onMounted, ref, computed, watch } from "vue";
import DownloadTable from "./DownloadTable.vue";
import { Copy, Search, Download, Inbox } from "lucide-vue-next";
import {
  api,
  aliyunLines,
  time,
  levels,
  copy,
  statuses,
  notify,
} from "./client";
const props = defineProps<{
  logs: boolean;
  zone: string;
  cfg: any;
  event: any;
}>();
const batch = ref(0);
const date = ref(""),
  id = ref(""),
  keyword = ref(""),
  level = ref(""),
  paused = ref(false),
  page = ref(0);
const runs = ref<any[]>([]),
  data = ref<any>(),
  loading = ref(false);
const query = computed(() =>
  new URLSearchParams({
    date: date.value,
    q: keyword.value,
    level: level.value,
    page: String(page.value),
  }).toString(),
);
async function list() {
  runs.value = await api("history/runs?" + query.value);
  id.value = runs.value[0]?.id || "";
}
async function search(first = false) {
  loading.value = true;
  try {
    if (props.logs) data.value = await api("logs?" + query.value);
    else {
      if (first) await list();
      data.value = await api(
        "history/runs/" +
          (first ? "latest" : id.value || "empty") +
          "?summary=1",
      );
      batch.value = Math.max(0, (data.value?.Batches?.length || 0) - 1);
      if (first && data.value) {
        id.value = data.value.ID;
        if (!runs.value.some((r) => r.id === id.value))
          runs.value.unshift({
            id: id.value,
            time: data.value.Start,
            status: data.value.Status,
            mode: data.value.Mode,
          });
      }
    }
  } catch (e: any) {
    notify(e.message);
  } finally {
    loading.value = false;
  }
}
onMounted(() => search(true));
watch(
  () => props.event,
  (e) => {
    if (!props.logs || !e || paused.value || page.value || !data.value) return;
    if (
      (date.value && date.value !== e.Time.substring(0, 10)) ||
      (level.value && level.value !== e.Level) ||
      !(e.Message + " " + e.Task)
        .toLowerCase()
        .includes(keyword.value.toLowerCase())
    )
      return;
    data.value = [e, ...data.value].slice(0, 200);
  },
);
async function changePage(n: number) {
  page.value = n;
  if (!props.logs) await list();
  await search();
}
</script>
<template>
  <article>
    <div class="row" v-if="logs">
      <label class="inline"
        >记录级别<select v-model="cfg.logging.level">
          <option v-for="l in levels" :key="l" :value="l">
            {{ l.toUpperCase() }}
          </option>
        </select></label
      >
      <button @click="paused = !paused">
        {{ paused ? "恢复实时" : "暂停实时" }}
      </button>
    </div>
    <div class="filters">
      <label
        >日期<input
          type="date"
          v-model="date"
          @change="
            page = 0;
            !logs && list();
          "
      /></label>
      <template v-if="logs">
        <label
          >筛选级别<select v-model="level">
            <option value="">全部级别</option>
            <option v-for="l in levels" :value="l" :key="l">
              {{ l.toUpperCase() }}
            </option>
          </select></label
        >
        <label
          >关键词<input
            v-model="keyword"
            @keyup.enter="changePage(0)"
            placeholder="信息或任务编号"
        /></label>
      </template>
      <label v-else
        >历史记录<select v-model="id">
          <option v-if="!runs.length" value="">暂无记录</option>
          <option v-for="r in runs" :value="r.id" :key="r.id">
            {{ time(r.time, zone) }} ·
            {{ r.mode === "node" ? "节点优选" : "CFST优选" }} ·
            {{ statuses[r.status] }}
          </option>
        </select></label
      >
      <button class="primary" @click="logs ? changePage(0) : search()">
        <Search />查询
      </button>
    </div>
    <div class="actions" v-if="page || (logs ? data : runs)?.length === 200">
      <button :disabled="!page" @click="changePage(page - 1)">上一页</button
      >{{ page + 1
      }}<button
        :disabled="(logs ? data : runs)?.length !== 200"
        @click="changePage(page + 1)"
      >
        下一页
      </button>
    </div>
  </article>
  <Transition name="fade" mode="out-in">
    <article v-if="loading">正在查询…</article>
    <article v-else-if="!data || (logs && !data.length)" class="adder">
      <Inbox />
      <h3>{{ logs ? "暂无匹配日志" : "暂无历史记录" }}</h3>
      <small v-if="!logs">任务完成后会在此显示测速和解析结果。</small>
    </article>
    <article v-else-if="logs" class="logs">
      <div class="row">
        <h3>系统事件</h3>
        <div class="actions">
          <a
            v-for="f in ['txt', 'json']"
            :key="f"
            :href="'/api/logs/export?' + query + '&format=' + f"
            ><Download />{{ f.toUpperCase() }}</a
          >
        </div>
      </div>
      <div v-for="(entry, i) in data" :key="i" class="log">
        <time>{{ time(entry.Time, zone) }}</time><b :class="entry.Level">{{
          entry.Level.toUpperCase()
        }}</b
        ><span
          >{{ entry.Message }} <small>{{ entry.Task }}</small></span
        >
      </div>
    </article>
    <div class="stack" v-else :key="data.ID">
      <article>
        <div class="row">
          <h3>{{ statuses[data.Status] }} · {{ time(data.Start, zone) }}</h3>
          <div class="actions">
            <a
              v-for="f in ['csv', 'json']"
              :key="f"
              :href="'/api/history/export?id=' + data.ID + '&format=' + f"
              ><Download />{{ f.toUpperCase() }}</a
            >
          </div>
        </div>
        <small
          >{{ data.Mode === "node" ? "节点优选" : "CFST优选"
          }}{{ data.CoreVersion ? " · mihomo " + data.CoreVersion : "" }}</small
        >
        <span>{{ data.Message }}</span>
        <span v-if="data.Old"
          >{{ data.Mode === "node" ? "节点 204 检测" : "检测 IP" }}
          <button class="plain" @click="copy(data.Old)">
            {{ data.Old }}<Copy />
          </button>
          · {{ data.Ping.Received }} / {{ data.Ping.Sent }}
          {{ data.Mode === "node" ? "次" : "包" }} ·
          {{ data.Ping.Latency.toFixed(2) }} ms ·
          {{ data.Mode === "node" ? "失败" : "丢包" }}
          {{ data.Ping.Loss }}%</span
        >
        <h3 v-if="data.Best">
          最佳 IP
          <button @click="copy(data.Best)">{{ data.Best }}<Copy /></button>
        </h3>
        <template v-if="data.Batches?.length">
          <div class="row">
            <h3>
              {{ data.Mode === "node" ? "测速结果" : "下载明细" }} ·
              {{ data.Batches[batch].Count }} 条
            </h3>
            <select
              aria-label="测速轮次"
              v-if="data.Batches.length > 1"
              v-model.number="batch"
            >
              <option v-for="(b, i) in data.Batches" :key="b.ID" :value="i">
                第 {{ Number(i) + 1 }} 轮 · {{ b.Endpoint }}
              </option>
            </select>
          </div>
          <small style="overflow-wrap: anywhere"
            >{{ data.Batches[batch].Endpoint }} · {{ zone }}</small
          >
          <DownloadTable
            :key="data.Batches[batch].ID"
            :attempt="data.Batches[batch].ID"
            :count="data.Batches[batch].Count"
            :run="data.ID"
            :minimum="data.Options.min_download_speed_mb_per_sec"
            :maximum="data.Maximum"
            :node="data.Mode === 'node'"
            :best="batch === data.Batches.length - 1 ? data.Best : ''"
            :zone="zone"
          />
          <small
            >测速结果含未达标的 IP。CSV 和 JSON 导出保留最终优选结果。</small
          >
        </template>
        <small v-else-if="data.Endpoint">{{ data.Endpoint }}</small>
        <div v-if="data.Results?.length" class="scroll">
          <table>
            <thead>
              <tr>
                <th>IPv4</th>
                <th>收 / 发</th>
                <th>延迟</th>
                <th>丢包率</th>
                <th>下载速度</th>
                <th>地区</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="v in data.Results" :key="v.IP">
                <td>
                  <button class="plain" @click="copy(v.IP)">
                    {{ v.IP }}<Copy />
                  </button>
                </td>
                <td>{{ v.Received }} / {{ v.Sent }}</td>
                <td>{{ v.Latency.toFixed(2) }} ms</td>
                <td>{{ v.Loss }}%</td>
                <td>{{ v.Speed.toFixed(2) }} MB/s</td>
                <td>{{ v.Colo }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </article>
      <article v-if="data.Changes?.length">
        <h3>解析变更</h3>
        <div v-for="(v, i) in data.Changes" :key="i" class="stack">
          <b
            >{{ v.Domain }} · {{ v.Provider }}
            {{
              v.Provider === "aliyun" ? (aliyunLines.get(v.Line) ?? v.Line) : ""
            }}</b
          >
          <div>
            原记录
            <button
              class="plain"
              v-for="r in v.Before"
              :key="r.id"
              @click="copy(r.content)"
            >
              {{ r.content }}<Copy />
            </button>
            · 已清理 {{ v.Deleted?.length || 0 }} 条 ·
            {{ v.Error || (v.Changed ? "已更新" : "无需修改") }}
          </div>
        </div>
      </article>
    </div>
  </Transition>
</template>

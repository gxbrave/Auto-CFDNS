<script setup lang="ts">
import { ref, onMounted } from "vue";
import { Cpu, Download, Upload, LoaderCircle } from "lucide-vue-next";
import { api, notify } from "./client";

const info = ref<{
  version: string;
  asset: string;
  arch: string;
  pinned: string;
}>();
const pending = ref(""),
  error = ref("");
const file = ref<HTMLInputElement>();
onMounted(async () => {
  try {
    info.value = await api("mihomo");
  } catch (e: any) {
    error.value = e.message;
  }
});
async function install(upload?: File) {
  if (!info.value || pending.value) return;
  pending.value = upload ? "正在校验上传文件" : "正在从 GitHub 获取最新稳定版";
  error.value = "";
  try {
    const res = await api(
      "mihomo/" + (upload ? "upload" : "update"),
      upload || {},
    );
    info.value.version = res.version;
    notify("mihomo " + res.version + " 已安装");
  } catch (e: any) {
    error.value = e.message;
  } finally {
    pending.value = "";
  }
}
function chooseFile() {
  const f = file.value?.files?.[0];
  if (!f || !file.value) return;
  file.value.value = "";
  void install(f);
}
</script>
<template>
  <article>
    <div class="row">
      <h3>
        <Cpu />mihomo 内核
        <small v-if="info">Linux · {{ info.arch.toUpperCase() }}</small>
      </h3>
      <span class="core-state" :class="{ ready: info?.version }">
        <LoaderCircle v-if="pending" class="spin" />{{
          pending || (info ? info.version || "未安装" : "读取中…")
        }}
      </span>
    </div>
    <div class="actions">
      <button class="primary" :disabled="!!pending || !info" @click="install()">
        <Download />从 GitHub {{ info?.version ? "更新" : "安装" }}
      </button>
      <button :disabled="!!pending || !info" @click="file?.click()">
        <Upload />手动上传
      </button>
      <input
        hidden
        type="file"
        ref="file"
        aria-label="选择 mihomo 内核"
        @change="chooseFile"
        @input.stop
      />
    </div>
    <small v-if="info"
      >仅接受当前架构的官方稳定版，校验后供下次任务使用。离线安装可上传
      <a
        :href="
          'https://github.com/MetaCubeX/mihomo/releases/download/' +
          info.pinned +
          '/' +
          info.asset
        "
        target="_blank"
        rel="noopener"
        >{{ info.asset }}</a>。</small
    >
    <small v-if="error" role="alert">{{ error }}</small>
  </article>
</template>
<style scoped>
.core-state {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 13px;
  background: #f2f4f7;
  padding: 5px 10px;
  border-radius: 7px;
  color: var(--muted);
}
.ready {
  background: #eaf8f5;
  color: var(--teal);
}
a {
  display: inline;
  padding: 0;
  border: 0;
  color: var(--teal);
  white-space: normal;
  text-decoration: underline;
}
[role="alert"] {
  color: #ac4325;
}
</style>

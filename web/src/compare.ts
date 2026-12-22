import { onBeforeUnmount, reactive } from "vue";

type Item = {
  url: string;
  Speed?: number;
  NodeLatency?: number;
  Elapsed?: number;
  Bytes?: number;
  Error?: string;
};
export function useComparison() {
  const state = reactive({
    ip: "",
    seconds: 10,
    startedIP: "",
    items: [] as Item[],
    running: false,
    done: 0,
    message: "",
  });
  let controller: AbortController | undefined;
  function stop() {
    controller?.abort();
  }
  onBeforeUnmount(stop);
  async function start(endpoints: { value: string }[], node = false) {
    if (state.running) return;
    const urls = endpoints.map((e) => e.value.trim());
    if (!urls.length || urls.some((v) => !v)) {
      state.message = "请先补全测速地址";
      return;
    }
    controller = new AbortController();
    state.message = "";
    state.running = true;
    state.startedIP = state.ip.trim();
    state.done = 0;
    state.items = urls.map((url) => ({ url }));
    try {
      const response = await fetch("/api/optimizer/download", {
        method: "POST",
        headers: { "X-Auto-CFDNS": "1", "Content-Type": "application/json" },
        body: JSON.stringify({
          ...(node ? { node: true } : {}),
          ip: state.startedIP,
          seconds: state.seconds,
          urls,
        }),
        signal: controller.signal,
      });
      if (!response.ok)
        throw new Error((await response.json()).error || "无法启动测速");
      if (!response.body) throw new Error("浏览器无法读取测速结果");
      const reader = response.body.getReader(),
        decoder = new TextDecoder();
      let buffer = "";
      for (;;) {
        const { done, value } = await reader.read();
        if (done) break;
        buffer += decoder.decode(value, { stream: true });
        let pos;
        while ((pos = buffer.indexOf("\n")) !== -1) {
          const row = JSON.parse(buffer.slice(0, pos));
          buffer = buffer.slice(pos + 1);
          Object.assign(state.items[row.Index], row);
          state.done++;
        }
      }
      if (state.done !== urls.length) throw new Error("连接已断开，测速未完成");
    } catch (e: any) {
      state.message = controller.signal.aborted ? "已停止测速" : e.message;
    } finally {
      state.running = false;
      controller = undefined;
    }
  }
  return { state, start, stop };
}

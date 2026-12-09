// Shared WebSocket helper: JSON frames {"v":1,...}, reconnect with backoff + jitter.
export function connect({ path, fatal = [], onMessage, onOpen, onStatus, onFatal }) {
  let ws = null, timer = null, tries = 0, stopped = false;

  const url = (location.protocol === 'https:' ? 'wss://' : 'ws://') + location.host + path;

  function open() {
    onStatus?.({ state: 'connecting' });
    ws = new WebSocket(url);
    ws.onopen = () => { tries = 0; onStatus?.({ state: 'open' }); onOpen?.(); };
    ws.onmessage = (ev) => {
      let msg;
      try { msg = JSON.parse(ev.data); } catch { return; }
      if (msg && typeof msg.type === 'string') onMessage?.(msg);
    };
    ws.onclose = (ev) => {
      ws = null;
      if (stopped) return;
      if (fatal.includes(ev.code)) { stopped = true; onStatus?.({ state: 'closed', code: ev.code }); onFatal?.(ev.code); return; }
      // 1 s, 2 s, 4 s ... capped at 30 s, plus up to 1 s of jitter.
      const delay = Math.min(30000, 1000 * 2 ** tries++) + Math.random() * 1000;
      onStatus?.({ state: 'retry', code: ev.code, delay });
      timer = setTimeout(open, delay);
    };
  }

  open();
  return {
    send(msg) {
      if (!ws || ws.readyState !== WebSocket.OPEN) return false;
      ws.send(JSON.stringify({ v: 1, ...msg }));
      return true;
    },
    stop() { stopped = true; clearTimeout(timer); ws?.close(); },
  };
}

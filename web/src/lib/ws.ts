import type { WSEnvelope } from '../types/api';

export type WSConnectionState = 'connecting' | 'connected' | 'reconnecting' | 'disconnected';

interface ClientWSOptions {
  onEvent: (envelope: WSEnvelope) => void;
  onStateChange: (state: WSConnectionState) => void;
  onReconnect?: () => void;
}

export class ClientWebSocket {
  private ws: WebSocket | null = null;
  private closed = false;
  private attempt = 0;
  private hasConnectedOnce = false;
  private reconnectTimer: number | null = null;
  private opts: ClientWSOptions;

  constructor(opts: ClientWSOptions) {
    this.opts = opts;
  }

  start() {
    this.closed = false;
    window.addEventListener('online', this.handleWake);
    document.addEventListener('visibilitychange', this.handleVisibility);
    this.connect();
  }

  stop() {
    this.closed = true;
    window.removeEventListener('online', this.handleWake);
    document.removeEventListener('visibilitychange', this.handleVisibility);
    if (this.reconnectTimer !== null) {
      window.clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
    if (this.ws) {
      try {
        this.ws.close(1000, 'client signout');
      } catch {
        // Ignore close errors.
      }
      this.ws = null;
    }
    this.opts.onStateChange('disconnected');
  }

  private handleWake = () => {
    if (this.closed) return;
    if (!this.ws || this.ws.readyState === WebSocket.CLOSED) {
      if (this.reconnectTimer !== null) {
        window.clearTimeout(this.reconnectTimer);
        this.reconnectTimer = null;
      }
      this.attempt = 0;
      this.connect();
    }
  };

  private handleVisibility = () => {
    if (document.visibilityState === 'visible') {
      this.handleWake();
    }
  };

  private connect() {
    if (this.closed) return;
    this.opts.onStateChange(this.hasConnectedOnce ? 'reconnecting' : 'connecting');

    const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
    const url = `${proto}//${window.location.host}/api/ws/client`;

    let ws: WebSocket;
    try {
      ws = new WebSocket(url);
    } catch {
      this.scheduleReconnect();
      return;
    }
    this.ws = ws;

    ws.onopen = () => {
      if (this.closed || this.ws !== ws) return;
      const reconnected = this.hasConnectedOnce;
      this.hasConnectedOnce = true;
      this.attempt = 0;
      this.opts.onStateChange('connected');
      if (reconnected) {
        this.opts.onReconnect?.();
      }
    };

    ws.onmessage = (event) => {
      if (this.closed || this.ws !== ws) return;
      try {
        const parsed = JSON.parse(String(event.data)) as WSEnvelope;
        if (parsed && typeof parsed.type === 'string') {
          this.opts.onEvent(parsed);
        }
      } catch {
        // Ignore malformed frames.
      }
    };

    ws.onerror = () => {
      // onclose handles reconnection.
    };

    ws.onclose = () => {
      if (this.ws === ws) {
        this.ws = null;
      }
      if (!this.closed) {
        this.scheduleReconnect();
      }
    };
  }

  private scheduleReconnect() {
    if (this.closed || this.reconnectTimer !== null) return;
    this.opts.onStateChange('reconnecting');
    const base = Math.min(20000, 1000 * Math.pow(2, Math.min(this.attempt, 5)));
    const jitter = Math.floor(Math.random() * 400);
    this.attempt += 1;
    this.reconnectTimer = window.setTimeout(() => {
      this.reconnectTimer = null;
      this.connect();
    }, base + jitter);
  }
}

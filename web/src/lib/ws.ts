import type { WSEnvelope } from '../types/api';

export type WSConnectionState = 'connecting' | 'connected' | 'reconnecting' | 'disconnected';

interface ClientWSOptions {
  onEvent: (envelope: WSEnvelope) => void;
  onStateChange: (state: WSConnectionState) => void;
  onReconnect?: () => void;
  onWake?: () => void;
}

export class ClientWebSocket {
  private ws: WebSocket | null = null;
  private closed = false;
  private attempt = 0;
  private hasConnectedOnce = false;
  private suppressReconnectCallback = false;
  private hiddenAt: number | null = null;
  private reconnectTimer: number | null = null;
  private opts: ClientWSOptions;

  constructor(opts: ClientWSOptions) {
    this.opts = opts;
  }

  start() {
    this.closed = false;
    window.addEventListener('online', this.handleWake);
    window.addEventListener('pageshow', this.handlePageShow);
    document.addEventListener('visibilitychange', this.handleVisibility);
    this.connect();
  }

  stop() {
    this.closed = true;
    window.removeEventListener('online', this.handleWake);
    window.removeEventListener('pageshow', this.handlePageShow);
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

  /**
   * Forces a fresh WebSocket connection (healing half-open iOS PWA sockets).
   * When silent=true, skips triggering onReconnect on open (caller already refreshed data).
   */
  reconnect(silent = false) {
    if (this.closed) return;
    if (this.reconnectTimer !== null) {
      window.clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
    if (this.ws && this.ws.readyState === WebSocket.CONNECTING) {
      return;
    }
    if (this.ws) {
      const old = this.ws;
      this.ws = null;
      try {
        old.close(1000, 'client refresh');
      } catch {
        // Ignore close errors.
      }
    }
    this.suppressReconnectCallback = silent;
    this.attempt = 0;
    this.connect();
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
    } else {
      this.opts.onWake?.();
    }
  };

  private handlePageShow = (event: PageTransitionEvent) => {
    if (this.closed || !event.persisted) return;
    this.handleWake();
  };

  private handleVisibility = () => {
    if (this.closed) return;
    if (document.visibilityState === 'hidden') {
      this.hiddenAt = Date.now();
      return;
    }
    if (document.visibilityState === 'visible') {
      const hiddenMs = this.hiddenAt ? Date.now() - this.hiddenAt : 0;
      this.hiddenAt = null;

      if (!this.ws || this.ws.readyState === WebSocket.CLOSED) {
        this.handleWake();
      } else if (hiddenMs >= 15000) {
        // iOS standalone PWAs often keep a half-open socket after sleep/backgrounding.
        this.reconnect(false);
      } else if (hiddenMs >= 3000) {
        this.opts.onWake?.();
      }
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
      const suppress = this.suppressReconnectCallback;
      this.hasConnectedOnce = true;
      this.suppressReconnectCallback = false;
      this.attempt = 0;
      this.opts.onStateChange('connected');
      if (reconnected && !suppress) {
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

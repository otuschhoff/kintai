export interface LiveEvent {
  type: string;
  payload?: unknown;
  timestamp: string;
}

export function connectSSE(
  onEvent: (ev: LiveEvent) => void,
  onStatus: (connected: boolean) => void
): () => void {
  if (typeof EventSource === 'undefined') {
    onStatus(false);
    return () => {};
  }
  const source = new EventSource('/api/v1/events', { withCredentials: true });
  source.onopen = () => onStatus(true);
  source.onerror = () => onStatus(false);

  for (const kind of ['clock', 'absence_submitted', 'workflow_decision', 'correction_submitted']) {
    source.addEventListener(kind, (raw: Event) => {
      const msg = raw as MessageEvent<string>;
      try {
        onEvent(JSON.parse(msg.data) as LiveEvent);
      } catch {
        // ignore malformed event frames
      }
    });
  }

  return () => {
    source.close();
    onStatus(false);
  };
}

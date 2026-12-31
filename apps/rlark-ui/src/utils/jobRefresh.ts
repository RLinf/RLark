// One request per filter scope. A late completion from an old scope must
// never clear a newer request, even if the transport ignores cancellation.
export function createJobRefresh() {
  let current:
    { controller: AbortController; pending?: Promise<void> } | undefined;
  return {
    cancel() {
      current?.controller.abort();
      current = undefined;
    },
    run(load: (signal: AbortSignal) => Promise<void>) {
      if (current?.pending) return current.pending;
      // A completed list may still have a background directory lookup.
      current?.controller.abort();
      const controller = new AbortController();
      const pending = load(controller.signal).finally(() => {
        if (current?.controller === controller) current.pending = undefined;
      });
      current = { controller, pending };
      return pending;
    },
  };
}

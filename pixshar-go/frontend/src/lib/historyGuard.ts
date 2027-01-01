type PopStateHandler = (event: PopStateEvent) => void;

let guard: PopStateHandler | null = null;

// Chromium calls popstate listeners in the order they were added, capturing or not. The app
// imports this file before it starts Inertia, whose own listener would swap the page first.
window.addEventListener("popstate", (event) => guard?.(event));

/** Sees Back and Forward before Inertia does; returns how to stop. */
export function guardHistory(handler: PopStateHandler): () => void {
  guard = handler;
  return () => {
    if (guard === handler) guard = null;
  };
}

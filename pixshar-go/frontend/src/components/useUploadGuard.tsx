import { useEffect, useRef, useState, type RefObject } from "react";
import { router } from "@inertiajs/react";
import { useTranslations } from "next-intl";
import AlertDialog from "@/components/AlertDialog";
import { guardHistory } from "../lib/historyGuard";

/**
 * Asks before a running upload is left, and stops one whose window or page is gone.
 * Render `prompt` inside the window that is being left.
 */
export function useUploadGuard(uploading: boolean, abort: RefObject<boolean>) {
  const t = useTranslations("upload.leave");
  const [leave, setLeave] = useState<{ proceed: () => void } | null>(null);
  const confirmed = useRef(false);

  useEffect(
    () => () => {
      abort.current = true;
    },
    [abort],
  );

  useEffect(() => {
    if (!uploading) return;
    const page = {
      state: window.history.state as unknown,
      url: window.location.href,
    };
    confirmed.current = false;

    function wasConfirmed() {
      const passes = confirmed.current;
      confirmed.current = false;
      return passes;
    }
    function goOn(navigate: () => void) {
      ask(() => {
        confirmed.current = true;
        navigate();
      });
    }
    function onBeforeUnload(event: BeforeUnloadEvent) {
      event.preventDefault();
    }
    const stopGuardingHistory = guardHistory((event) => {
      if (wasConfirmed()) return;
      event.stopImmediatePropagation();
      // The browser has already moved when it reports Back or Forward.
      window.history.pushState(page.state, "", page.url);
      goOn(() => window.history.back());
    });
    // A visit that replaces the page is the app's own, such as a closed gallery's redirect.
    const stopWatchingVisits = router.on("before", ({ detail: { visit } }) => {
      if (visit.replace || visit.async || wasConfirmed()) return;
      goOn(() => router.visit(visit.url));
      return false;
    });
    window.addEventListener("beforeunload", onBeforeUnload);
    return () => {
      stopGuardingHistory();
      stopWatchingVisits();
      window.removeEventListener("beforeunload", onBeforeUnload);
      setLeave(null);
    };
  }, [uploading]);

  // Escape also reaches the window behind an open question; asking again then means no.
  function ask(proceed: () => void) {
    setLeave((open) => (open ? null : { proceed }));
  }

  return {
    ask,
    prompt: (
      <AlertDialog
        open={leave !== null}
        title={t("title")}
        description={t("description")}
        cancelLabel={t("keep")}
        confirmLabel={t("stop")}
        destructive
        onCancel={() => setLeave(null)}
        onConfirm={() => {
          setLeave(null);
          leave?.proceed();
        }}
      />
    ),
  };
}

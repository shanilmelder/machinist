import React, { useEffect, useRef } from "react";
import { X } from "lucide-react";
import { cn } from "@/lib/utils";

// useDialogKeys closes a dialog on Escape, unless it is busy.
function useDialogKeys(onClose, busy) {
  const onCloseRef = useRef(onClose);
  onCloseRef.current = onClose;
  useEffect(() => {
    const onKeyDown = event => {
      if (event.key === "Escape" && !busy) onCloseRef.current?.();
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [busy]);
}

// Dialog is a modal with a title, an optional line under it, and a close
// button. Escape and a click outside close it, unless it is busy.
export function Dialog({ id, title, meta, busy = false, wide = false, onClose, children }) {
  useDialogKeys(onClose, busy);
  return <div className="modal-backdrop" onClick={event => { if (event.target === event.currentTarget && !busy) onClose(); }}>
    <div className={cn("modal", wide ? "modal-wide" : "modal-narrow")} role="dialog" aria-modal="true" aria-labelledby={id}>
      <header className="modal-head">
        <div>
          <h2 id={id}>{title}</h2>
          {meta && <p className="modal-meta">{meta}</p>}
        </div>
        <button type="button" className="icon-button" onClick={onClose} disabled={busy} aria-label="Close">
          <X className="size-4" aria-hidden="true" />
        </button>
      </header>
      {children}
    </div>
  </div>;
}

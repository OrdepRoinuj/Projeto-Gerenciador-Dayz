import type { ReactNode } from "react";
import type { XMLView } from "../xml";

/** Cabecalho comum das telas de arquivo do Editor. */
export function FileHead({ title, slug, view, extra, children }: { title: string; slug: string; view?: XMLView; extra?: ReactNode; children?: ReactNode }) {
  return (
    <header className="page-head">
      <div>
        <h1>{title}</h1>
        <p className="muted">
          {slug} · <span className="mono">{view?.path}</span>
          {view?.in_draft && <span className="chip draft-chip">no rascunho</span>}
          {extra}
        </p>
      </div>
      {children && <div className="head-actions">{children}</div>}
    </header>
  );
}
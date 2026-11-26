/** Mostra um diff unificado com as linhas coloridas (+ adicionada, - removida, @@ bloco). */
export function DiffView({ text }: { text: string }) {
  if (!text) return <p className="muted small">Sem diferenças.</p>;
  return (
    <pre className="log diff" aria-label="Diferenças">
      {text.split("\n").map((l, i) => {
        const cls = l.startsWith("+++") || l.startsWith("---") ? "d-file" : l.startsWith("@@") ? "d-hunk" : l.startsWith("+") ? "d-add" : l.startsWith("-") ? "d-del" : undefined;
        return (
          <span key={i} className={cls}>
            {l}
            {"\n"}
          </span>
        );
      })}
    </pre>
  );
}
export function Placeholder({ title }: { title: string }) {
  return (
    <>
      <header className="page-head">
        <h1>{title}</h1>
      </header>
      <div className="card empty">Esta tela chega nas próximas fatias da F2. Por enquanto, use o <code>ord</code> na linha de comando.</div>
    </>
  );
}
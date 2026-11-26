import { Navigate, Route, Routes, useLocation } from "react-router";
import { useAuth } from "./auth";
import { Layout } from "./components/Layout";
import { Login } from "./pages/Login";
import { Overview } from "./pages/Overview";
import { Placeholder } from "./pages/Placeholder";
import { areas } from "./nav";

export function App() {
  const { status } = useAuth();
  const location = useLocation();

  if (status === "loading") {
    return (
      <div className="splash" role="status">
        Carregando…
      </div>
    );
  }
  if (status === "anon") {
    // Guarda o link direto para voltar a ele depois do login (spec §12.3).
    const from = location.pathname === "/login" ? "/ops/overview" : location.pathname + location.search;
    return (
      <Routes>
        <Route path="/login" element={<Login from={from} />} />
        <Route path="*" element={<Navigate to="/login" replace state={{ from }} />} />
      </Routes>
    );
  }
  const placeholders = areas[0].screens.filter((s) => s.id !== "overview");
  return (
    <Routes>
      <Route element={<Layout />}>
        <Route path="/ops/overview" element={<Overview />} />
        {placeholders.map((s) => (
          <Route key={s.id} path={s.path + "/*"} element={<Placeholder title={s.label} />} />
        ))}
        <Route path="*" element={<Navigate to="/ops/overview" replace />} />
      </Route>
    </Routes>
  );
}
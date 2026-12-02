import { lazy, Suspense } from "react";
import { Navigate, Route, Routes, useLocation } from "react-router";
import { useAuth } from "./auth";
import { Layout } from "./components/Layout";
import { Login } from "./pages/Login";
import { Overview } from "./pages/Overview";
import { Instances } from "./pages/Instances";
import { InstanceDetail } from "./pages/InstanceDetail";
import { Queue } from "./pages/Queue";
import { Depot } from "./pages/Depot";
import { Backups } from "./pages/Backups";
import { Rcon } from "./pages/Rcon";
import { Audit } from "./pages/Audit";
import { Services } from "./pages/Services";
import { Settings } from "./pages/Settings";
import { Account } from "./pages/Account";
import { ContentLoot } from "./pages/ContentLoot";
import { ContentHealth } from "./pages/ContentHealth";
import { ContentDefinitions } from "./pages/ContentDefinitions";
import { ContentEconomyCore } from "./pages/ContentEconomyCore";
import { ContentConfigs } from "./pages/ContentConfigs";
import { ContentValidate } from "./pages/ContentValidate";
import { ContentPublish } from "./pages/ContentPublish";
import { ContentEvents } from "./pages/ContentEvents";
import { ContentAttachments } from "./pages/ContentAttachments";
import { ContentPresets } from "./pages/ContentPresets";
import { ContentGlobals } from "./pages/ContentGlobals";
import { ContentWeather } from "./pages/ContentWeather";
import { ContentGameplay } from "./pages/ContentGameplay";
import { ContentLoadout } from "./pages/ContentLoadout";

// O Leaflet so baixa quando alguem abre Spawns no mapa ou Territorios.
const ContentMap = lazy(() => import("./pages/ContentMap").then((m) => ({ default: m.ContentMap })));
const ContentTerritories = lazy(() => import("./pages/ContentTerritories").then((m) => ({ default: m.ContentTerritories })));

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
  const stateFrom = (location.state as { from?: string } | null)?.from;
  const targetAfterLogin = stateFrom && !stateFrom.startsWith("/login") ? stateFrom : "/ops/overview";

  if (status === "anon") {
    // Guarda o link direto para voltar a ele depois do login (spec §12.3).
    const from = location.pathname === "/login" ? targetAfterLogin : location.pathname + location.search;
    return (
      <Routes>
        <Route path="/login" element={<Login from={from} />} />
        <Route path="*" element={<Navigate to="/login" replace state={{ from }} />} />
      </Routes>
    );
  }
  return (
    <Routes>
      <Route path="/login" element={<Navigate to={targetAfterLogin} replace />} />
      <Route element={<Layout />}>
        <Route path="/ops/overview" element={<Overview />} />
        <Route path="/ops/instances" element={<Instances />} />
        <Route path="/ops/instances/:slug" element={<InstanceDetail />} />
        <Route path="/ops/services" element={<Services />} />
        <Route path="/ops/queue" element={<Queue />} />
        <Route path="/ops/mods" element={<Depot />} />
        <Route path="/ops/backups" element={<Backups />} />
        <Route path="/ops/rcon" element={<Rcon />} />
        <Route path="/ops/rcon/:slug" element={<Rcon />} />
        <Route path="/ops/audit" element={<Audit />} />
        <Route path="/ops/settings" element={<Settings />} />
        <Route path="/ops/account" element={<Account />} />
        <Route path="/content/:slug/types" element={<ContentLoot />} />
        <Route path="/content/:slug/loot" element={<ContentLoot />} />
        <Route path="/content/:slug/health" element={<ContentHealth />} />
        <Route path="/content/:slug/definitions" element={<ContentDefinitions />} />
        <Route path="/content/:slug/economy-core" element={<ContentEconomyCore />} />
        <Route path="/content/:slug/configs" element={<ContentConfigs />} />
        <Route path="/content/:slug/validate" element={<ContentValidate />} />
        <Route path="/content/:slug/publish" element={<ContentPublish />} />
        <Route path="/content/:slug/events" element={<ContentEvents />} />
        <Route path="/content/:slug/attachments" element={<ContentAttachments />} />
        <Route path="/content/:slug/presets" element={<ContentPresets />} />
        <Route path="/content/:slug/globals" element={<ContentGlobals />} />
        <Route path="/content/:slug/weather" element={<ContentWeather />} />
        <Route path="/content/:slug/gameplay" element={<ContentGameplay />} />
        <Route path="/content/:slug/loadout" element={<ContentLoadout />} />
        <Route path="/content/:slug/map" element={<Suspense fallback={<p className="muted">Carregando o mapa…</p>}><ContentMap /></Suspense>} />
        <Route path="/content/:slug/territories" element={<Suspense fallback={<p className="muted">Carregando territórios…</p>}><ContentTerritories /></Suspense>} />
        <Route path="*" element={<Navigate to="/ops/overview" replace />} />
      </Route>
    </Routes>
  );
}
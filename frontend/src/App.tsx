import { lazy, Suspense, useEffect, useRef, useState } from "react";
import type { ReactNode } from "react";
import { Navigate, Route, Routes, useLocation } from "react-router-dom";
import { LoaderCircle } from "lucide-react";
import { useAuth } from "./components/AuthContext";
import { isWelcomeEntry } from "./lib/prologue";
import { authDestination } from "./lib/authDestination";
import { BrandMark } from "./components/Brand";
import {
  REPLAY_PROLOGUE_EVENT,
  WelcomePrologue,
  hasSeenWelcomePrologue,
} from "./components/WelcomePrologue";

// Prioritize lightweight independent chunks for public emergency pages first
const QuickCheckin = lazy(() => import("./pages/QuickCheckin"));
const KillSwitch = lazy(() => import("./pages/KillSwitch"));
const Verify = lazy(() => import("./pages/Verify"));
const Recover = lazy(() => import("./pages/Recover"));
const Login = lazy(() => import("./pages/Login"));
const Setup = lazy(() => import("./pages/Setup"));

// Console shell and authenticated pages loaded on demand
// Wait for the shell outside the nested route's Suspense boundary. Otherwise
// React can display the outer fallback for another cycle after all assets arrive.
// Keep these imports behind Protected: public emergency links never wait for them.
function preloadConsolePage(path: string) {
  switch (path) {
    case "/": return import("./pages/Dashboard");
    case "/vault": return import("./pages/Vault");
    case "/public-legacy": return import("./pages/PublicLegacy");
    case "/agents": return import("./pages/Agents");
    case "/notifications": return import("./pages/Notifications");
    case "/people": case "/witnesses": case "/recipients": return import("./pages/PeopleHub");
    case "/settings": case "/deploy": case "/workbench": case "/governance": return import("./pages/SystemHub");
  }
}

function Layout() {
  const entryPath = useRef(useLocation().pathname);
  const [shell, setShell] = useState<typeof import("./components/Layout")>();
  const [error, setError] = useState<Error>();
  useEffect(() => {
    let active = true;
    Promise.all([import("./components/Layout"), preloadConsolePage(entryPath.current)])
      .then(([loaded]) => { if (active) setShell(loaded); })
      .catch(reason => { if (active) setError(reason instanceof Error ? reason : new Error("加载失败")); });
    return () => { active = false; };
  }, []);
  if (error) throw error;
  return shell ? <shell.Layout /> : <FullScreenLoading />;
}
const Dashboard = lazy(() => import("./pages/Dashboard"));
const Vault = lazy(() => import("./pages/Vault"));
const PublicLegacy = lazy(() => import("./pages/PublicLegacy"));
const Notifications = lazy(() => import("./pages/Notifications"));
const Agents = lazy(() => import("./pages/Agents"));
const PeopleHub = lazy(() => import("./pages/PeopleHub"));
const SystemHub = lazy(() => import("./pages/SystemHub"));

function FullScreenLoading() {
  return (
    <div className="app-background flex min-h-screen items-center justify-center">
      <div className="text-center">
        <div className="mx-auto mb-4 flex justify-center">
          <BrandMark size={48} preset="arch-glow" />
        </div>
        <div className="flex items-center justify-center gap-2 text-xs text-[#646875]">
          <LoaderCircle size={14} className="animate-spin text-[#14161f]" />
          加载中…
        </div>
      </div>
    </div>
  );
}

function Protected({ children }: { children: ReactNode }) {
  const { profile, bootstrap, loading } = useAuth();
  const location = useLocation();
  if (loading) return <FullScreenLoading />;
  const needsSetup = bootstrap && !bootstrap.initialized;
  if (needsSetup || !profile) {
    return <Navigate to={needsSetup ? "/setup" : "/login"} replace state={{ from: `${location.pathname}${location.search}${location.hash}` }} />;
  }
  return children;
}

function AuthGate({ children }: { children: ReactNode }) {
  const { loading } = useAuth();
  if (loading) return <FullScreenLoading />;
  return children;
}

function RedirectPreservingHash({ to }: { to: string }) {
  const { hash } = useLocation();
  return <Navigate to={`${to}${hash}`} replace />;
}

function AppRoutes() {
  const { bootstrap, profile, loading } = useAuth();
  const location = useLocation();
  const signedIn = Boolean(profile);
  const eligible = isWelcomeEntry(location.pathname, location.state);
  const [firstVisit, setFirstVisit] = useState(() => eligible && !hasSeenWelcomePrologue());
  const [replay, setReplay] = useState(false);

  useEffect(() => {
    // Never interrupt an active session, a deep link, or a later sign-out.
    if (signedIn || !eligible) setFirstVisit(false);
  }, [signedIn, eligible]);

  useEffect(() => {
    setReplay(false);
    if (!signedIn) return;
    const onReplay = () => setReplay(true);
    window.addEventListener(REPLAY_PROLOGUE_EVENT, onReplay);
    return () => window.removeEventListener(REPLAY_PROLOGUE_EVENT, onReplay);
  }, [location.key, signedIn]);

  const isEmergencyRoute = ["/quick-checkin", "/kill-switch", "/verify", "/recover"].some(
    (p) => location.pathname === p || location.pathname.startsWith(`${p}/`),
  );

  return (
    <>
      <Suspense fallback={<FullScreenLoading />}>
        <Routes>
          {/* Public emergency routes: NEVER wait for /auth/me or global loading */}
          <Route path="/quick-checkin" element={<QuickCheckin />} />
          <Route path="/kill-switch" element={<KillSwitch />} />
          <Route path="/verify" element={<Verify />} />
          <Route path="/recover" element={<Recover />} />

          <Route
            path="/setup"
            element={
              <AuthGate>
                {bootstrap?.initialized ? <Navigate to={authDestination(location.state)} replace /> : <Setup />}
              </AuthGate>
            }
          />
          <Route path="/login" element={<AuthGate><Login /></AuthGate>} />

          <Route element={<Protected><Layout /></Protected>}>
            <Route index element={<Dashboard />} />
            <Route path="/vault" element={<Vault />} />
            <Route path="/public-legacy" element={<PublicLegacy />} />
            <Route path="/notifications" element={<Notifications />} />
            <Route path="/agents" element={<Agents />} />
            <Route path="/people" element={<PeopleHub />} />
            <Route path="/recipients" element={<RedirectPreservingHash to="/people?tab=recipients" />} />
            <Route path="/witnesses" element={<RedirectPreservingHash to="/people?tab=witnesses" />} />
            <Route path="/settings" element={<SystemHub />} />
            <Route path="/workbench" element={<RedirectPreservingHash to="/settings?tab=general" />} />
            <Route path="/governance" element={<RedirectPreservingHash to="/settings?tab=security" />} />
            <Route path="/deploy" element={<RedirectPreservingHash to="/settings?tab=deploy" />} />
          </Route>

          <Route path="*" element={<Navigate to="/" replace />} />
        </Routes>
      </Suspense>

      {!isEmergencyRoute && (
        <WelcomePrologue
          open={replay ? signedIn : firstVisit && eligible && !loading && !signedIn}
          replay={replay}
          onClose={() => { setFirstVisit(false); setReplay(false); }}
        />
      )}
    </>
  );
}

export default function App() {
  return <AppRoutes />;
}

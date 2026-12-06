import "./theme.css";
import { t } from "./i18n";
import { useEffect, useRef, useState } from "react";
import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { HashRouter, Navigate, Route, Routes, useParams } from "react-router-dom";
import ErrorBoundary from "./components/ErrorBoundary";
import TopBar from "./components/TopBar";
import HomePage from "./pages/HomePage";
import BookPage from "./pages/BookPage";
import BookListPage from "./pages/BookListPage";
import SearchPage from "./pages/SearchPage";
import LoginPage from "./pages/LoginPage";
import AdminUsersPage from "./pages/AdminUsersPage";
import AdminLibraryPage from "./pages/AdminLibraryPage";
import ReaderPage from "./pages/ReaderPage";
import ListsPage from "./pages/ListsPage";
import SyncPage from "./pages/SyncPage";
import { setUnauthorizedHandler } from "./api/api";
import { fetchConfig } from "./api/fetchBooks";
import { fetchMe, logout } from "./api/auth";
import "./Root.css";

const DEFAULT_AUTH_PROVIDERS = {
  localLogin: true,
  oidc: { enabled: false, name: "", loginUrl: "" },
  proxyAuth: { enabled: false, logoutUrl: "" },
};

const normalizeAuthProviders = (ap) => ({
  localLogin: ap?.localLogin !== false,
  oidc: {
    enabled: Boolean(ap?.oidc?.enabled),
    name: ap?.oidc?.name ?? "",
    loginUrl: ap?.oidc?.loginUrl ?? "",
  },
  proxyAuth: {
    enabled: Boolean(ap?.proxyAuth?.enabled),
    logoutUrl: ap?.proxyAuth?.logoutUrl ?? "",
  },
});

const KeyedBookPage = ({ user, sync }) => {
  const { bookId } = useParams();
  return <BookPage key={bookId} user={user} sync={sync} />;
};

const KeyedReaderPage = () => {
  const { bookId } = useParams();
  return <ReaderPage key={bookId} />;
};

const KeyedBookListPage = ({ kind }) => {
  const params = useParams();
  const id =
    kind === "author"
      ? params.authorId
      : kind === "series"
        ? params.seriesId
        : params.shelfId;
  return <BookListPage key={`${kind}:${id ?? ""}`} kind={kind} />;
};

const AppShell = ({ queryClient }) => {
  const [user, setUser] = useState(null);
  const [authRequired, setAuthRequired] = useState(false);
  const [isDesktop, setIsDesktop] = useState(false);
  const [sync, setSync] = useState(null);
  const [version, setVersion] = useState("");
  const [authProviders, setAuthProviders] = useState(DEFAULT_AUTH_PROVIDERS);
  const [authChecked, setAuthChecked] = useState(false);
  const authRequiredRef = useRef(false);

  const meQuery = useQuery({
    queryKey: ["auth", "me"],
    queryFn: ({ signal }) => fetchMe({ signal }),
    retry: 1,
    staleTime: Infinity,
  });

  useEffect(() => {
    if (!meQuery.isSuccess) return;
    const res = meQuery.data ?? {};
    const required = Boolean(res.authRequired);
    authRequiredRef.current = required;
    setUser(res.user ?? null);
    setAuthRequired(required);
    setIsDesktop(Boolean(res.desktop));
    setSync(res.sync ?? null);
    setVersion(res.version ?? "");
    setAuthProviders(normalizeAuthProviders(res.authProviders));
    setAuthChecked(true);
  }, [meQuery.isSuccess, meQuery.data]);

  useEffect(() => {
    setUnauthorizedHandler(() => {
      setUser((prev) => {
        if (prev !== null || authRequiredRef.current) {
          queryClient.clear();
        }
        return null;
      });
    });
    return () => setUnauthorizedHandler(null);
  }, [queryClient]);

  const configQuery = useQuery({
    queryKey: ["config"],
    queryFn: ({ signal }) => fetchConfig({ signal }),
    enabled: authChecked && (!authRequired || Boolean(user)),
  });

  const config = configQuery.data ?? null;

  const handleLogin = (loggedInUser) => {
    setUser(loggedInUser);
    queryClient.invalidateQueries({ predicate: (q) => q.queryKey[0] !== "auth" });
  };

  const handleLogout = () => {
    logout()
      .catch(() => null)
      .then((res) => {
        queryClient.clear();
        setUser(null);
        const target = res?.logoutUrl || authProviders.proxyAuth?.logoutUrl;
        if (target) {
          window.location.assign(target);
        }
      });
  };

  if (meQuery.isError && !authChecked) {
    return (
      <div style={{ padding: 48, textAlign: "center" }} role="alert">
        <p>{t("auth.loadError")}</p>
        <button
          type="button"
          className="btn btn-primary"
          onClick={() => meQuery.refetch()}
        >
          {t("auth.retry")}
        </button>
      </div>
    );
  }

  if (!authChecked) {
    return <div style={{ padding: 48, textAlign: "center" }}>{t("loading")}</div>;
  }

  if (authRequired && !user) {
    return <LoginPage onLogin={handleLogin} authProviders={authProviders} />;
  }

  const layout = (children) => (
    <>
      <TopBar
        user={user}
        desktop={isDesktop}
        sync={sync}
        onLogout={isDesktop ? undefined : handleLogout}
      />
      <main className="root-main">{children}</main>
      <footer className="root-footer">
        <div className="container">
          {t("footer")}
          {version && <span className="root-footer__version"> · {version}</span>}
        </div>
      </footer>
    </>
  );

  return (
    <HashRouter>
      <Routes>
        <Route path="/" element={layout(<HomePage config={config} />)} />
        <Route path="/search" element={layout(<SearchPage config={config} />)} />
        <Route
          path="/lists"
          element={user ? layout(<ListsPage />) : <Navigate to="/" replace />}
        />
        <Route
          path="/book/:bookId"
          element={layout(<KeyedBookPage user={user} sync={sync} />)}
        />
        {(sync || isDesktop) && (
          <Route path="/sync" element={layout(<SyncPage />)} />
        )}
        {/* Reader uses its own minimal interface without the main header */}
        <Route path="/read/:bookId" element={<KeyedReaderPage />} />
        <Route
          path="/author/:authorId"
          element={layout(<KeyedBookListPage kind="author" />)}
        />
        <Route
          path="/series/:seriesId"
          element={layout(<KeyedBookListPage kind="series" />)}
        />
        <Route
          path="/shelf/:shelfId"
          element={layout(<KeyedBookListPage kind="shelf" />)}
        />
        <Route
          path="/admin/users"
          element={
            user?.role === "admin" && !isDesktop
              ? layout(<AdminUsersPage me={user} />)
              : <Navigate to="/" replace />
          }
        />
        <Route
          path="/admin/library"
          element={
            user?.role === "admin"
              ? layout(<AdminLibraryPage />)
              : <Navigate to="/" replace />
          }
        />
        <Route path="*" element={<Navigate to="/" replace />} />
      </Routes>
    </HashRouter>
  );
};

const Root = () => {
  const [queryClient] = useState(
    () =>
      new QueryClient({
        defaultOptions: {
          queries: {
            retry: 1,
            refetchOnWindowFocus: false,
            staleTime: 30_000,
          },
        },
      })
  );

  return (
    <ErrorBoundary>
      <QueryClientProvider client={queryClient}>
        <AppShell queryClient={queryClient} />
      </QueryClientProvider>
    </ErrorBoundary>
  );
};

export default Root;

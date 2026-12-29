// The application root: providers (query cache, API client, appearance,
// router, node scope, toasts) and the session gate. Signed-out visitors get
// the login page; everyone else gets the shell with the routed pages.
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { LinkProvider } from '@astryxdesign/core/Link';
import { Button } from '@astryxdesign/core/Button';
import { Center } from '@astryxdesign/core/Center';
import { EmptyState } from '@astryxdesign/core/EmptyState';
import { LayerProvider } from '@astryxdesign/core/Layer';
import { lazy, Suspense, useCallback, useEffect, useState, type ReactNode } from 'react';
import { ApiError } from './api/client';
import { ApiProvider, qk, ScopeProvider, useSession } from './api/context';
import { apiBaseFor } from './lib/basePath';
import { Link, RouterProvider } from './lib/router';
import { BrandingProvider } from './lib/branding';
import { AppearanceProvider } from './lib/theme';
import { LoginPage } from './pages/LoginPage';
import { errorText, FullPageSpinner } from './components/Feedback';

const Shell = lazy(async () => ({ default: (await import('./components/Shell')).Shell }));

/** A QueryClient with defaults suited to a dashboard polling one API. */
export function makeQueryClient(): QueryClient {
  return new QueryClient({
    defaultOptions: {
      queries: {
        staleTime: 5_000,
        refetchOnWindowFocus: true,
        retry: (count, err) => {
          if (err instanceof ApiError && err.status >= 400 && err.status < 500) return false;
          return count < 2;
        },
      },
      mutations: { retry: false },
    },
  });
}

/** Providers shared by the app and the component tests. */
export function AppProviders({
  basePath,
  client,
  apiBase,
  children,
}: {
  basePath: string;
  client: QueryClient;
  /** Overrides the API base derived from basePath (tests use an absolute URL). */
  apiBase?: string;
  children: ReactNode;
}) {
  return (
    <QueryClientProvider client={client}>
      <ApiProvider baseUrl={apiBase ?? apiBaseFor(basePath)} onUnauthenticated={() => client.setQueryData(qk.me, null)}>
        <RouterProvider basePath={basePath}>
          <BrandingProvider>
            <AppearanceProvider>
              <LinkProvider component={Link}>
                <LayerProvider>
                  <ScopeProvider>{children}</ScopeProvider>
                </LayerProvider>
              </LinkProvider>
            </AppearanceProvider>
          </BrandingProvider>
        </RouterProvider>
      </ApiProvider>
    </QueryClientProvider>
  );
}

/** How often the session check repeats while the server gives no answer. */
export const SESSION_RETRY_MS = 5_000;

/** The session check failed, which says nothing about the session: asking for a
 * password here would look like a sign-out. */
function SessionUnavailable({ error, retry }: { error: unknown; retry: () => void }) {
  useEffect(() => {
    const timer = setInterval(retry, SESSION_RETRY_MS);
    return () => clearInterval(timer);
  }, [retry]);
  return (
    <Center minHeight="100dvh">
      <EmptyState
        headingLevel={1}
        title="kudurru does not answer now"
        description={`${errorText(error)}. The dashboard tries again every few seconds.`}
        actions={<Button label="Try again now" onClick={retry} />}
      />
    </Center>
  );
}

function Gate() {
  const session = useSession();
  const { refetch } = session;
  const retry = useCallback(() => void refetch(), [refetch]);
  // A retry clears the error and is pending again. The page stays, with the last
  // error, until there is an answer.
  const [lastError, setLastError] = useState<unknown>(null);
  if (session.error && session.error !== lastError) setLastError(session.error);
  if (session.isPending && session.errorUpdateCount === 0) return <FullPageSpinner label="Connecting to kudurru" />;
  if (session.data === undefined) return <SessionUnavailable error={session.error ?? lastError} retry={retry} />;
  if (!session.data) return <LoginPage />;
  return (
    <Suspense fallback={<FullPageSpinner label="Loading dashboard" />}>
      <Shell />
    </Suspense>
  );
}

export function App({ basePath, apiBase }: { basePath: string; apiBase?: string }) {
  const [client] = useState(makeQueryClient);
  return (
    <AppProviders basePath={basePath} client={client} {...(apiBase ? { apiBase } : {})}>
      <Gate />
    </AppProviders>
  );
}

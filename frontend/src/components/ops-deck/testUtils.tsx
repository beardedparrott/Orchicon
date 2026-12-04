// testUtils.tsx — the shared harness for the Ops Deck component tests.
//
// WHY THIS EXISTS: this repo's suite is mostly source-assertion and pure-function
// tests and had no jsdom/@testing-library path before this feature. The Ops Deck's
// acceptance criteria are about what RENDERS and what an interaction SENDS, so the
// page needs real rendering — one harness, here, rather than each test inventing
// its own providers.
//
// It gives a test four things:
//   1. a TanStack Query client with retries off and polling off (a 5 s refetch
//      interval must never keep a test alive),
//   2. router CONTEXT over the real generated route tree, so `<Link to="/projects/$id">`
//      resolves to a real href and a test can assert on it. It is
//      `RouterContextProvider`, NOT `RouterProvider`: the latter would render the
//      matched route's component instead of the tree under test,
//   3. `afterEach(cleanup)`, because this project runs vitest with `globals: false`
//      and Testing Library only auto-cleans when globals are on — without this,
//      every render in a file accumulates into the next test's DOM,
//   4. `mockMatchMedia` for the reduced-motion criterion (jsdom has no matchMedia).
//
// Usage:  renderWithProviders(<OpsDeckPage …/>)
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  RouterContextProvider,
  createMemoryHistory,
  createRouter,
} from "@tanstack/react-router";
import { cleanup, render, type RenderResult } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, vi } from "vitest";

import { routeTree } from "@/routeTree.gen";

// globals:false means Testing Library's own auto-cleanup is not registered.
// Registering it here (this module is imported by every jsdom test in this folder)
// keeps each test's DOM isolated.
afterEach(cleanup);

/**
 * makeTestQueryClient returns a client tuned for tests: no retries (a failing
 * query fails immediately instead of after three timeouts) and no scheduled
 * refetch, so mounting a page whose hook carries `refetchInterval: 5000` cannot
 * leave a timer running behind the test.
 */
export function makeTestQueryClient(): QueryClient {
  return new QueryClient({
    defaultOptions: {
      queries: {
        retry: false,
        gcTime: 0,
        staleTime: 0,
        refetchInterval: false as never,
        refetchOnWindowFocus: false,
      },
      mutations: { retry: false },
    },
  });
}

export interface RenderWithProvidersResult extends RenderResult {
  queryClient: QueryClient;
}

/**
 * renderWithProviders mounts `ui` inside the query provider and the real router
 * context, started at `initialPath` so relative links resolve as they do in the app.
 */
export function renderWithProviders(
  ui: ReactNode,
  opts?: { initialPath?: string; queryClient?: QueryClient },
): RenderWithProvidersResult {
  const queryClient = opts?.queryClient ?? makeTestQueryClient();
  const router = createRouter({
    routeTree,
    history: createMemoryHistory({ initialEntries: [opts?.initialPath ?? "/ops-deck"] }),
  });
  const result = render(
    <QueryClientProvider client={queryClient}>
      <RouterContextProvider router={router}>{ui}</RouterContextProvider>
    </QueryClientProvider>,
  );
  return Object.assign(result, { queryClient });
}

/**
 * renderWithQuery renders a component with ONLY the query provider — for a
 * component that contains no links and so needs no router context.
 */
export function renderWithQuery(ui: ReactNode, queryClient?: QueryClient): RenderWithProvidersResult {
  const qc = queryClient ?? makeTestQueryClient();
  const result = render(<QueryClientProvider client={qc}>{ui}</QueryClientProvider>);
  return Object.assign(result, { queryClient: qc });
}

/**
 * mockMatchMedia installs a `prefers-reduced-motion` answer and returns the mock,
 * so a test can assert the animated classes are absent. jsdom has no matchMedia at
 * all, which `usePrefersReducedMotion` tolerates; a test that cares installs this.
 */
export function mockMatchMedia(reduceMotion: boolean) {
  const mql = {
    matches: reduceMotion,
    media: "(prefers-reduced-motion: reduce)",
    onchange: null,
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
    addListener: vi.fn(),
    removeListener: vi.fn(),
    dispatchEvent: vi.fn(),
  };
  vi.stubGlobal("matchMedia", vi.fn(() => mql));
  return mql;
}

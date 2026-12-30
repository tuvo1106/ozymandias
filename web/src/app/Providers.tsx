import { QueryClientProvider } from "@tanstack/react-query";
import { useState, type ReactNode } from "react";
import { createQueryClient } from "../lib/queryClient";
import { LoginGate } from "./LoginGate";

/**
 * App-wide context providers. The QueryClient is created per mount: a module-level one would leak
 * cached responses between tests.
 */
export function Providers({ children }: { children: ReactNode }) {
  const [client] = useState(createQueryClient);
  return (
    <QueryClientProvider client={client}>
      <LoginGate>{children}</LoginGate>
    </QueryClientProvider>
  );
}

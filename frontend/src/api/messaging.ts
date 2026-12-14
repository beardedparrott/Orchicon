// MessagingService query + mutation hooks (TanStack Query + Connect-ES).
// Messaging epic 9/11: Control → Messaging GUI. Credential VALUES are write-only inputs:
// they are sent once (ValidateCredentials, then CreateConnection/UpdateConnection.credentialValues)
// and never read back — the UI renders "•••• saved" instead.
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

import { messagingClient } from "@/api/clients";
import type {
  ConnectorKind,
  GetMessagingAccessResponse,
  MessagingDelivery,
  MessagingFullsendGrant,
  RunSelfTestResponse,
  ValidateCredentialsResponse,
} from "@/api/gen/orchicon/api/v1/messaging_service_pb";
import type {
  MessagingConnection,
  MessagingConnectionStatus,
  MessagingLink,
} from "@/api/gen/orchicon/api/v1/messaging_pb";

export const messagingKeys = {
  all: ["messaging"] as const,
  kinds: () => ["messaging", "kinds"] as const,
  access: () => ["messaging", "access"] as const,
  connections: () => ["messaging", "connections"] as const,
  status: (id: string) => ["messaging", "status", id] as const,
  links: (connectionId?: string) => ["messaging", "links", connectionId ?? ""] as const,
  manifest: () => ["messaging", "slack-manifest"] as const,
  deadLetters: (connectionId: string) => ["messaging", "dead-letters", connectionId] as const,
  grants: (connectionId: string) => ["messaging", "fullsend-grants", connectionId] as const,
  pairing: (codeId: string) => ["messaging", "pairing", codeId] as const,
};

export function useConnectorKinds() {
  return useQuery({
    queryKey: messagingKeys.kinds(),
    queryFn: async () =>
      (await messagingClient.listConnectorKinds({})).kinds ?? [],
  });
}

export function useMessagingAccess() {
  return useQuery({
    queryKey: messagingKeys.access(),
    queryFn: async () =>
      (await messagingClient.getMessagingAccess({})) as GetMessagingAccessResponse,
  });
}

export function useConnections() {
  return useQuery({
    queryKey: messagingKeys.connections(),
    queryFn: async () =>
      (await messagingClient.listConnections({})).connections ?? [],
  });
}

// Status polls every 10 s (the status page pill), but stops polling while the tab is hidden —
// the page is the only consumer and nobody watches a hidden tab.
export function useConnectionStatus(id: string | undefined) {
  return useQuery({
    queryKey: messagingKeys.status(id ?? ""),
    queryFn: async () =>
      (await messagingClient.getConnectionStatus({ id: id ?? "" })).status,
    enabled: !!id,
    refetchInterval: 10_000,
  });
}

export function useLinks(connectionId?: string, includeRevoked = false) {
  return useQuery({
    queryKey: [...messagingKeys.links(connectionId), includeRevoked] as const,
    queryFn: async () =>
      (await messagingClient.listLinks({ connectionId, includeRevoked })).links ?? [],
  });
}

export function useSlackManifest() {
  return useQuery({
    queryKey: messagingKeys.manifest(),
    queryFn: async () => await messagingClient.getSlackManifest({}),
    staleTime: Infinity, // the manifest is deployment-static
  });
}

export function useDeadLetters(connectionId: string) {
  return useQuery({
    queryKey: messagingKeys.deadLetters(connectionId),
    queryFn: async () =>
      (await messagingClient.listDeadLetterDeliveries({ connectionId })).deliveries ?? [],
    enabled: !!connectionId,
  });
}

export function useFullsendGrants(connectionId: string) {
  return useQuery({
    queryKey: messagingKeys.grants(connectionId),
    queryFn: async () =>
      (await messagingClient.listFullsendGrants({ connectionId })).grants ?? [],
    enabled: !!connectionId,
  });
}

export function useValidateCredentials() {
  return useMutation({
    mutationFn: async (input: { kind: string; appToken: string; botToken: string; connectionId?: string }) =>
      (await messagingClient.validateCredentials({
        kind: input.kind,
        appToken: input.appToken,
        botToken: input.botToken,
        connectionId: input.connectionId ?? "",
      })) as ValidateCredentialsResponse,
  });
}

// useSaveSlackConnection stores (or rotates) the two Slack tokens as tenant secrets. The
// connection is created DISABLED when it does not exist yet: a half-finished setup persists as a
// disabled connection and the wizard resumes from server state (plan D7). The plaintext tokens
// are passed in ONCE and the caller must clear its field state right after.
export function useSaveSlackConnection() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (input: {
      connectionId?: string;
      appToken: string;
      botToken: string;
      teamName?: string;
    }) => {
      const credentialValues = { app_token: input.appToken, bot_token: input.botToken };
      if (input.connectionId) {
        return (
          await messagingClient.updateConnection({
            id: input.connectionId,
            credentialValues,
          })
        ).connection as MessagingConnection | undefined;
      }
      const displayName = input.teamName ? `Slack — ${input.teamName}` : "Slack";
      return (
        await messagingClient.createConnection({
          kind: "slack",
          displayName,
          enabled: false,
          credentialValues,
        })
      ).connection as MessagingConnection | undefined;
    },
    onSuccess: () => qc.invalidateQueries({ queryKey: messagingKeys.connections() }),
  });
}

export function useUpdateConnection() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (input: {
      id: string;
      enabled?: boolean;
      displayName?: string;
      credentialValues?: { [key: string]: string };
    }) =>
      (
        await messagingClient.updateConnection({
          id: input.id,
          enabled: input.enabled,
          displayName: input.displayName,
          credentialValues: input.credentialValues,
        })
      ).connection as MessagingConnection | undefined,
    onSuccess: () => qc.invalidateQueries({ queryKey: messagingKeys.connections() }),
  });
}

export function useDeleteConnection() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (id: string) => await messagingClient.deleteConnection({ id }),
    onSuccess: () => qc.invalidateQueries({ queryKey: messagingKeys.connections() }),
  });
}

export function useRevokeLink() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (id: string) =>
      (await messagingClient.revokeLink({ id })).link as MessagingLink | undefined,
    onSuccess: () => qc.invalidateQueries({ queryKey: messagingKeys.all }),
  });
}

export function useUpdateLink() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (input: {
      id: string;
      defaultProjectId?: string;
      defaultMode?: string;
      defaultModelRef?: string;
      favouriteModelRefs?: string[];
      alertPrefsJson?: string;
      quietHours?: { start: string; end: string; tz: string };
      fullsendTtlSeconds?: number;
    }) =>
      (
        await messagingClient.updateLink({
          id: input.id,
          defaultProjectId: input.defaultProjectId,
          defaultMode: input.defaultMode,
          defaultModelRef: input.defaultModelRef,
          favouriteModelRefs:
            input.favouriteModelRefs !== undefined
              ? { refs: input.favouriteModelRefs }
              : undefined,
          alertPrefsJson: input.alertPrefsJson,
          quietHours: input.quietHours,
          fullsendTtlSeconds: input.fullsendTtlSeconds,
        })
      ).link as MessagingLink | undefined,
    onSuccess: () => qc.invalidateQueries({ queryKey: messagingKeys.all }),
  });
}

export function useCreatePairingCode() {
  return useMutation({
    mutationFn: async (connectionId: string) =>
      await messagingClient.createPairingCode({ connectionId }),
  });
}

// Polls GetPairingStatus every 2 s while the code is pending; stops on linked/expired (the RPC
// contract says clients poll — plan D1).
export function usePairingStatus(codeId: string | undefined, enabled = true) {
  return useQuery({
    queryKey: messagingKeys.pairing(codeId ?? ""),
    queryFn: async () => await messagingClient.getPairingStatus({ codeId: codeId ?? "" }),
    enabled: enabled && !!codeId,
    refetchInterval: (q) => (q.state.data?.state === "pending" ? 2_000 : false),
  });
}

// retryDelivery requeues one dead-lettered delivery and wakes the delivery worker (AC6).
export async function retryDelivery(id: string) {
  return (await messagingClient.retryDelivery({ id })).delivery;
}

export function useRunSelfTest() {
  return useMutation({
    mutationFn: async (input: { connectionId: string; includeUserSteps: boolean; linkId?: string }) =>
      (await messagingClient.runSelfTest({
        connectionId: input.connectionId,
        includeUserSteps: input.includeUserSteps,
        linkId: input.linkId ?? "",
      })) as RunSelfTestResponse,
  });
}

export type {
  ConnectorKind,
  MessagingConnection,
  MessagingConnectionStatus,
  MessagingDelivery,
  MessagingFullsendGrant,
  MessagingLink,
};
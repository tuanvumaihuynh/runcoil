import { useQueryClient } from "@tanstack/react-query";

import { api, client } from "@/api/client";
import { invokeBody } from "@/features/tasks/invoke-input";
import { usePagedQuery } from "@/lib/paged-query";

const refetchInterval = 10_000;

export function useTasks(projectId: string, { archived = false }: { archived?: boolean } = {}) {
  return usePagedQuery({
    path: "/projects/{projectId}/tasks",
    params: { path: { projectId }, query: { archived } },
    fetchPage: ({ pageSize, pageToken, signal }) =>
      client.GET("/projects/{projectId}/tasks", {
        params: { path: { projectId }, query: { archived, pageSize, pageToken } },
        signal,
      }),
    refetchInterval,
  });
}

export function useApps(projectId: string) {
  return api.useQuery(
    "get",
    "/projects/{projectId}/apps",
    { params: { path: { projectId } } },
    { refetchInterval: 30_000 },
  );
}

export function useTask(projectId: string, taskId: string) {
  return api.useQuery(
    "get",
    "/projects/{projectId}/tasks/{taskId}",
    { params: { path: { projectId, taskId } } },
    { refetchInterval: ({ state }) => (state.data === undefined ? false : refetchInterval) },
  );
}

export type InvokeTaskVariables = {
  projectId: string;
  taskId: string;
  inputText: string;
  idempotencyKey: string;
};

export function useInvokeTask() {
  const queryClient = useQueryClient();
  const mutation = api.useMutation("post", "/projects/{projectId}/tasks/{taskId}/invoke", {
    // Not awaited: the caller leaves for the new Run without waiting for these refetches.
    onSuccess: (_run, { params }) => {
      void queryClient.invalidateQueries({ queryKey: ["get", "/projects/{projectId}/runs"] });
      void queryClient.invalidateQueries({
        queryKey: api.queryOptions("get", "/projects/{projectId}/tasks/{taskId}", {
          params: { path: params.path },
        }).queryKey,
      });
    },
  });

  function toRequest({ projectId, taskId, inputText, idempotencyKey }: InvokeTaskVariables) {
    return {
      params: { path: { projectId, taskId } },
      body: { idempotencyKey },
      // The body is the input text as typed. See invokeBody.
      bodySerializer: () => invokeBody(inputText, idempotencyKey),
    };
  }

  return {
    ...mutation,
    mutate: (variables: InvokeTaskVariables, options?: Parameters<typeof mutation.mutate>[1]) =>
      mutation.mutate(toRequest(variables), options),
  };
}

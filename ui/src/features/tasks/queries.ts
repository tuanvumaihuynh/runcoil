import { useQueryClient } from "@tanstack/react-query";

import { api, client } from "@/api/client";
import { usePagedQuery } from "@/lib/paged-query";

const refetchInterval = 10_000;

export function useTasks(projectId: string) {
  return usePagedQuery({
    path: "/projects/{projectId}/tasks",
    params: { path: { projectId } },
    fetchPage: ({ pageSize, pageToken, signal }) =>
      client.GET("/projects/{projectId}/tasks", {
        params: { path: { projectId }, query: { pageSize, pageToken } },
        signal,
      }),
    refetchInterval,
  });
}

export function useTask(projectId: string, taskId: string) {
  return api.useQuery(
    "get",
    "/projects/{projectId}/tasks/{taskId}",
    { params: { path: { projectId, taskId } } },
    { refetchInterval: ({ state }) => (state.data === undefined ? false : refetchInterval) },
  );
}

// Send the input text through the body serializer, as typed. See invokeBody.
export function useInvokeTask() {
  const queryClient = useQueryClient();

  return api.useMutation("post", "/projects/{projectId}/tasks/{taskId}/invoke", {
    onSuccess: (_run, { params }) =>
      Promise.all([
        queryClient.invalidateQueries({ queryKey: ["get", "/projects/{projectId}/runs"] }),
        queryClient.invalidateQueries({
          queryKey: api.queryOptions("get", "/projects/{projectId}/tasks/{taskId}", {
            params: { path: params.path },
          }).queryKey,
        }),
      ]),
  });
}

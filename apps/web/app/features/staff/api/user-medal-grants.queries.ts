import { useMutation, useQueryClient } from "@tanstack/react-query"

import { medalKeys } from "~/features/economy/api/medals.queries"
import { medalAdministrationKeys } from "~/features/staff/api/medal-administration.queries"
import { apiClient } from "~/shared/api/client"
import { ApiProblemError } from "~/shared/api/problem"

export function useGrantUserMedal(userId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (input: {
      csrfToken: string
      idempotencyKey: string
      medalId: string
      reason: string
    }) => {
      const { data, error, response } = await apiClient.POST(
        "/api/v1/admin/users/{user_id}/medals",
        {
          params: {
            path: { user_id: userId },
            header: {
              "X-CSRF-Token": input.csrfToken,
              "Idempotency-Key": input.idempotencyKey,
            },
          },
          body: { medal_id: input.medalId, reason: input.reason },
        }
      )
      if (!response.ok || !data) {
        throw new ApiProblemError(response.status, error)
      }
      return data
    },
    onSuccess: async () => {
      await Promise.all([
        queryClient.invalidateQueries({
          queryKey: medalAdministrationKeys.overview(),
        }),
        queryClient.invalidateQueries({ queryKey: medalKeys.current(userId) }),
      ])
    },
  })
}

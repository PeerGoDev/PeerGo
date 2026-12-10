import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"

import { medalKeys } from "~/features/economy/api/medals.queries"
import { apiClient } from "~/shared/api/client"
import { ApiProblemError } from "~/shared/api/problem"

export const managedMedalHoldingKeys = {
  all: ["managed-medal-holdings"] as const,
  user: (userId: string) => ["managed-medal-holdings", userId] as const,
}

export function managedUserMedalHoldingsQueryOptions(userId: string) {
  return {
    queryKey: managedMedalHoldingKeys.user(userId),
    queryFn: async () => {
      const { data, error, response } = await apiClient.GET(
        "/api/v1/admin/users/{user_id}/medal-holdings",
        { params: { path: { user_id: userId } } }
      )
      if (!response.ok || !data) {
        throw new ApiProblemError(response.status, error)
      }
      return data
    },
  }
}

export function useManagedUserMedalHoldings(userId: string) {
  return useQuery(managedUserMedalHoldingsQueryOptions(userId))
}

export function useRevokeUserMedal(userId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (input: {
      csrfToken: string
      idempotencyKey: string
      medalId: string
      reason: string
    }) => {
      const { data, error, response } = await apiClient.POST(
        "/api/v1/admin/users/{user_id}/medals/{medal_id}/revoke",
        {
          params: {
            path: { user_id: userId, medal_id: Number(input.medalId) },
            header: {
              "X-CSRF-Token": input.csrfToken,
              "Idempotency-Key": input.idempotencyKey,
            },
          },
          body: { reason: input.reason },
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
          queryKey: managedMedalHoldingKeys.user(userId),
        }),
        queryClient.invalidateQueries({ queryKey: medalKeys.current(userId) }),
      ])
    },
  })
}

export function useReinstateUserMedal(userId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (input: {
      csrfToken: string
      idempotencyKey: string
      medalId: string
      reason: string
    }) => {
      const { data, error, response } = await apiClient.POST(
        "/api/v1/admin/users/{user_id}/medals/{medal_id}/reinstate",
        {
          params: {
            path: { user_id: userId, medal_id: Number(input.medalId) },
            header: {
              "X-CSRF-Token": input.csrfToken,
              "Idempotency-Key": input.idempotencyKey,
            },
          },
          body: { reason: input.reason },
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
          queryKey: managedMedalHoldingKeys.user(userId),
        }),
        queryClient.invalidateQueries({ queryKey: medalKeys.current(userId) }),
      ])
    },
  })
}

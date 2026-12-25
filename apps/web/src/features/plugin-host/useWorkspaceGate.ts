/**
 * 无 UI：轮询终端列表、上报账号下已有工作环境 id（供助手会话就绪判断）。
 */

import { useCallback, useEffect, useState } from 'react'
import { getCurrentAuthUserOrNull } from '@/shared/authRuntime'
import { fetchAccountTerminals } from './hostTerminalsApi'

export function useWorkspaceGate(): {
  ownedWorkspaceIds: string[]
  seeding: boolean
  hasUsableWorkspace: boolean
} {
  const loggedIn = !!getCurrentAuthUserOrNull()
  const [ownedWorkspaceIds, setOwnedWorkspaceIds] = useState<string[]>([])
  const [usableIds, setUsableIds] = useState<string[]>([])
  const [seeding, setSeeding] = useState(false)

  const refresh = useCallback(async () => {
    if (!loggedIn) {
      setOwnedWorkspaceIds([])
      setUsableIds([])
      setSeeding(false)
      return
    }
    const { terminals, seeding: nextSeeding } = await fetchAccountTerminals()
    setOwnedWorkspaceIds(terminals.map((row) => row.id))
    setUsableIds(
      terminals
        .filter((row) => row.workspaceOk || row.provisionedBy === 'platform')
        .map((row) => row.id),
    )
    setSeeding(nextSeeding)
  }, [loggedIn])

  useEffect(() => {
    if (!loggedIn) {
      setOwnedWorkspaceIds([])
      setUsableIds([])
      setSeeding(false)
      return
    }
    void refresh().catch(() => undefined)
  }, [loggedIn, refresh])

  useEffect(() => {
    if (!loggedIn) return
    const timer = window.setInterval(() => {
      void refresh().catch(() => undefined)
    }, seeding ? 2000 : 5000)
    return () => {
      window.clearInterval(timer)
    }
  }, [loggedIn, refresh, seeding])

  return {
    ownedWorkspaceIds,
    seeding,
    hasUsableWorkspace: usableIds.length > 0,
  }
}

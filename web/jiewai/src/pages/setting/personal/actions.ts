import { useRef, useState } from 'react'
import type { OAuthProvider } from '../../../api/authFlows'

type PersonalAction =
  | 'profile' | 'password' | 'sendEmail' | 'bindEmail' | OAuthProvider | 'invite'
  | 'addToken' | 'deleteToken' | 'delete'

export interface PersonalActions {
  pending: PersonalAction | null
  run: (action: PersonalAction, work: () => Promise<void>) => Promise<void>
}

export function usePersonalActions(): PersonalActions {
  const inFlight = useRef(false)
  const [pending, setPending] = useState<PersonalAction | null>(null)

  // Several Go handlers load the full user row before writing it back.
  async function run(action: PersonalAction, work: () => Promise<void>) {
    if (inFlight.current) return
    inFlight.current = true
    setPending(action)
    try {
      await work()
    } finally {
      inFlight.current = false
      setPending(null)
    }
  }

  return { pending, run }
}

export function errorMessage(error: unknown, fallback: string): string {
  return error instanceof Error && !(error instanceof TypeError) && error.message ? error.message : fallback
}

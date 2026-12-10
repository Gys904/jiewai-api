import { useTranslation } from 'react-i18next'
import { Button, Card } from '@heroui/react'
import { useLocation } from 'react-router'
import type { ProfileChanges } from '../../api/profile'
import { useAuth } from '../../contexts/auth'
import { usePersonalActions } from './personal/actions'
import { BindingCard } from './personal/BindingCard'
import { InviteCard, SystemTokenCard } from './personal/CredentialCards'
import { DeleteAccountCard } from './personal/DeleteAccountCard'
import { PasswordCard, ProfileCard } from './personal/ProfileCards'
import { SettingsFeedback } from './personal/SettingsFeedback'

interface SettingsNavigationState {
  changeDefaultPassword?: boolean
}

export function PersonalSettings() {
  const { user } = useAuth()
  const { state } = useLocation()
  if (!user) return null

  return <PersonalSettingsContent key={user.id} userId={user.id} navigation={state} />
}

function PersonalSettingsContent({ userId, navigation }: { userId: number; navigation: SettingsNavigationState | null }) {
  const { t } = useTranslation()
  const { profile, profileError, refreshingProfile, refresh, patchProfile } = useAuth()
  const actions = usePersonalActions()

  async function saveProfileChanges(changes: ProfileChanges) {
    patchProfile(userId, changes)
    await refresh({ afterWrite: true })
  }

  async function refreshProfile() {
    if (!await refresh({ afterWrite: true })) throw new Error('无法读取个人资料，请重试。')
  }

  const profileReady = profile !== null

  return (
    <section aria-label={t('个人资料')} className='@container flex w-full min-w-0 flex-col gap-5'>
      {!profileReady && profileError && (
        <Card className='rounded-2xl border border-border sm:p-5'>
          <Card.Content className='items-start gap-3'>
            <SettingsFeedback feedback={{ status: 'danger', text: profileError === true ? '无法读取个人资料，请重试。' : profileError }} />
            <Button size='sm' variant='outline' isDisabled={refreshingProfile} onPress={() => void refresh()}>
              {t('重新加载')}
            </Button>
          </Card.Content>
        </Card>
      )}
      <div className='grid grid-cols-1 items-start gap-5 @4xl:grid-cols-2 @7xl:grid-cols-[minmax(0,2fr)_minmax(0,1fr)]'>
        <div className='contents @7xl:grid @7xl:min-w-0 @7xl:grid-cols-2 @7xl:gap-5'>
          <ProfileCard profile={profile} actions={actions} onSaved={saveProfileChanges} />
          <PasswordCard actions={actions} isDisabled={!profileReady} requirePasswordChange={navigation?.changeDefaultPassword === true} />
          <div className='flex min-w-0 flex-col gap-5 @7xl:col-span-2'>
            <InviteCard inviteCode={profile?.aff_code} profileReady={profileReady} actions={actions} />
            <DeleteAccountCard username={profile?.username} role={profile?.role} actions={actions} />
          </div>
        </div>
        <div className='grid min-w-0 grid-cols-1 gap-5'>
          <BindingCard
            profile={profile} actions={actions} refreshProfile={refreshProfile}
            onEmailBound={(email) => {
              patchProfile(userId, { email })
              void refresh({ afterWrite: true })
            }}
          />
          <SystemTokenCard actions={actions} isDisabled={!profileReady} />
        </div>
      </div>
    </section>
  )
}

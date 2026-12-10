import { Navigate, useParams } from 'react-router'
import { DEFAULT_ADMIN_SETTING_PATH, SETTING_SECTIONS } from '../../routes/consolePaths'
import { AdminSettings } from './admin'

export function SettingPage() {
  const { section } = useParams()
  const selected = SETTING_SECTIONS.find(({ id }) => id === section?.toLowerCase())

  return selected ? <AdminSettings section={selected.id} /> : <Navigate to={DEFAULT_ADMIN_SETTING_PATH} replace />
}

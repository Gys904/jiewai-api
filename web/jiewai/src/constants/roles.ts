export const ROLE_ADMIN = 10
export const ROLE_ROOT = 100

export function roleLabel(role: number) {
  if (role >= ROLE_ROOT) return '超级管理员'
  if (role >= ROLE_ADMIN) return '管理员'
  return '普通用户'
}

/** 助手头像与头像图片读取（P50-B 从 HostBotSettingsModal 抽出）。 */
const AVATAR_SIZE = 128

export async function readAvatarFile(file: File): Promise<string> {
  const bitmap = await createImageBitmap(file)
  const canvas = document.createElement('canvas')
  canvas.width = AVATAR_SIZE
  canvas.height = AVATAR_SIZE
  const ctx = canvas.getContext('2d')
  if (!ctx) throw new Error('无法处理图片')
  const scale = Math.max(AVATAR_SIZE / bitmap.width, AVATAR_SIZE / bitmap.height)
  const w = bitmap.width * scale
  const h = bitmap.height * scale
  ctx.drawImage(bitmap, (AVATAR_SIZE - w) / 2, (AVATAR_SIZE - h) / 2, w, h)
  bitmap.close()
  const dataUrl = canvas.toDataURL('image/jpeg', 0.85)
  if (dataUrl.length > 180_000) throw new Error('图片太大，请换一张')
  return dataUrl
}

export function HostBotAvatar({
  title,
  avatarUrl,
  size = 'md',
}: {
  title: string
  avatarUrl?: string
  size?: 'md' | 'lg' | 'xl'
}) {
  const initial = (title || '助').trim().charAt(0).toUpperCase() || '助'
  const src = String(avatarUrl || '').trim()
  return (
    <span
      className={
        'host-bot-avatar' +
        (size === 'lg' ? ' is-lg' : '') +
        (size === 'xl' ? ' is-xl' : '')
      }
      aria-hidden
    >
      {src ? <img src={src} alt="" /> : <span className="host-bot-avatar-initial">{initial}</span>}
    </span>
  )
}

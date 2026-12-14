import { getLocale } from '../../i18n'
import './editor.css'
const files = import.meta.glob<Record<string, string>>(
  '../../locales/{ru,en}/{routes,services,geo,apply}.json',
  { eager: true, import: 'default' },
)
export function t(key: string) {
  for (const [path, dict] of Object.entries(files))
    if (
      path.includes('/' + getLocale() + '/') &&
      Object.hasOwnProperty.call(dict, key)
    )
      return dict[key]
  return key
}

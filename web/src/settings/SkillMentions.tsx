import { useT } from '../i18n'

export function SkillMentions({ skill }: { skill: { title: string; description: string; body: string } }) {
  const t = useT()
  const text = [skill.title, skill.description, skill.body].join(' ').toLowerCase()
  const found = [
    /\b(scripts?|shell|bash|powershell|python|node|terminal|commands?|comandos?|executar|execute|run)\b|\.(sh|py|js|ps1)\b/.test(
      text,
    ) && t('settings.skills.mentions.scripts'),
    /https?:|\b(web|sites?|websites?|urls?|browser|browse|internet|navegador|navegar|curl|wget|fetch|download|online|api)\b/.test(
      text,
    ) && t('settings.skills.mentions.web'),
    /\b(keys?|api[_ -]?keys?|tokens?|credentials?|secrets?|passwords?|chaves?|credenciais|segredos?|senhas?)\b/.test(
      text,
    ) && t('settings.skills.mentions.keys'),
  ].filter(Boolean)
  return (
    <span>
      {found.length
        ? t('settings.skills.mentions.found', { items: found.join(', ') })
        : t('settings.skills.mentions.none')}
    </span>
  )
}

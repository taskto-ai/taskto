import { useT } from '../i18n'
import { CodeBlock } from './CodeBlock'
import { Specimen } from './GalleryParts'

export const title = 'CodeBlock'

const TYPESCRIPT = `// Adds the days a plan still has
export function daysLeft(plan: Plan, today = new Date()): number {
  if (plan.done) return 0
  return Math.max(0, Math.ceil((plan.due - today) / 86_400_000))
}`

const DIFF = `--- a/plan.md
+++ b/plan.md
@@ -1,2 +1,2 @@
-Launch on Monday
+Launch on Tuesday`

const LONG = `taskto backup ${'--exclude a-folder-with-a-long-name '.repeat(8)}`

export default function CodeBlockGallery() {
  const t = useT()
  return (
    <Specimen caption={t('gallery.layout.codeBlocks')}>
      <div
        style={{ display: 'grid', gridTemplateColumns: 'minmax(0, 1fr)', gap: 'var(--space-3)', inlineSize: '100%' }}
      >
        <CodeBlock code={TYPESCRIPT} lang="ts" />
        <CodeBlock code={DIFF} lang="diff" />
        <CodeBlock code={LONG} lang="sh" />
        <CodeBlock code={LONG} lang="a-language-nobody-knows" />
        <CodeBlock code="taskto" />
      </div>
    </Specimen>
  )
}

import { mergeAttributes } from '@tiptap/core'
import { Image } from '@tiptap/extension-image'
import { Link } from '@tiptap/extension-link'
import { TaskItem, TaskList } from '@tiptap/extension-list'
import { TableKit } from '@tiptap/extension-table'
import { Markdown } from '@tiptap/markdown'
import { type Editor, EditorContent, useEditor } from '@tiptap/react'
import { StarterKit } from '@tiptap/starter-kit'
import { type ChangeEvent, type ClipboardEvent, type DragEvent, useEffect, useMemo, useRef, useState } from 'react'
import { useT } from '../i18n'
import { Button } from '../ui/Button'
import { Input } from '../ui/Input'
import { sameMarkdown } from './sameMarkdown'
import './VisualEditor.css'

const IMAGE_TYPES = /^image\/(png|jpeg|gif|webp|avif)$/i
const IMAGE_NAME = /\.(png|jpe?g|gif|webp|avif)$/i
const isImageFile = (file: File) => IMAGE_TYPES.test(file.type) || IMAGE_NAME.test(file.name)

export const markdownDestination = (href: string) =>
  href === '' || /[\s<>]/.test(href) || !balancedParens(href) ? `<${href.replace(/[<>\\]/g, '\\$&')}>` : href

function balancedParens(href: string) {
  let depth = 0
  for (const c of href) {
    if (c === '(') depth++
    else if (c === ')' && --depth < 0) return false
  }
  return depth === 0
}

const focused = (editor: Editor) => {
  editor.view.focus()
  return editor.chain().scrollIntoView()
}

const titled = (destination: string, title: string) =>
  title ? `${destination} "${title.replace(/["\\]/g, '\\$&')}"` : destination

const trailingSpace = (text: string) => /\s*$/.exec(text)?.[0] ?? ''

const ending = (markdown: string, original: string) => markdown.replace(/\s+$/, '') + trailingSpace(original)

export const serializeMarkdown = (editor: Pick<Editor, 'getMarkdown'>, original: string) =>
  ending(editor.getMarkdown(), original)

export function keepsMeaning(editor: Pick<Editor, 'getMarkdown' | 'markdown'>, original: string): boolean {
  const restyled = serializeMarkdown(editor, original)
  if (restyled === original) return true
  const markdown = editor.markdown
  if (!markdown || !sameMarkdown(original, restyled)) return false
  return ending(markdown.serialize(markdown.parse(restyled)), original) === restyled
}

const DestinationLink = Link.extend({
  renderMarkdown: (node, h) => {
    const text = h.renderChildren(node)
    return `[${text}](${titled(markdownDestination(String(node.attrs?.href ?? '')), String(node.attrs?.title ?? ''))})`
  },
})

interface LocalImageOptions {
  inline: boolean
  allowBase64: boolean
  HTMLAttributes: Record<string, unknown>
  resize: false
  resolveImage: (src: string) => string | null
  missingLabel: string
}

const LocalImage = Image.extend<LocalImageOptions>({
  addOptions() {
    const parent = this.parent?.()
    return {
      inline: parent?.inline ?? false,
      allowBase64: parent?.allowBase64 ?? false,
      HTMLAttributes: parent?.HTMLAttributes ?? {},
      resize: false,
      resolveImage: (src: string) => src,
      missingLabel: '',
    }
  },
  renderHTML({ HTMLAttributes }) {
    const resolved = this.options.resolveImage(String(HTMLAttributes.src ?? ''))
    if (resolved === null) {
      const label = String(HTMLAttributes.alt ?? '') || this.options.missingLabel
      return ['span', { class: 'kb-visual-image-missing', role: 'img', 'aria-label': label }, label]
    }
    return ['img', mergeAttributes(this.options.HTMLAttributes, HTMLAttributes, { src: resolved })]
  },
  renderMarkdown: (node) =>
    `![${String(node.attrs?.alt ?? '')}](${titled(markdownDestination(String(node.attrs?.src ?? '')), String(node.attrs?.title ?? ''))})`,
})

export function VisualEditor({
  value,
  onChange,
  label,
  resolveImage,
  onUploadImage,
  onUploadingChange,
  onUnsupported,
  autoFocus = false,
}: {
  value: string
  onChange: (value: string) => void
  label: string
  resolveImage: (src: string) => string | null
  onUploadImage: (file: File) => Promise<string | null>
  onUploadingChange?: (uploading: boolean) => void
  onUnsupported: (value: string) => void
  autoFocus?: boolean
}) {
  const t = useT()
  const onChangeRef = useRef(onChange)
  onChangeRef.current = onChange
  const resolveRef = useRef(resolveImage)
  resolveRef.current = resolveImage
  const uploadRef = useRef(onUploadImage)
  uploadRef.current = onUploadImage
  const uploadingRef = useRef(onUploadingChange)
  uploadingRef.current = onUploadingChange
  const unsupportedRef = useRef(onUnsupported)
  unsupportedRef.current = onUnsupported
  const missingLabel = t('knowledge.editor.imageUnavailable')
  const translate = useRef(t)
  translate.current = t
  const last = useRef(value)
  const original = useRef(value)
  const lossless = useRef(false)
  const fileInput = useRef<HTMLInputElement>(null)
  const [uploading, setUploading] = useState(false)

  const extensions = useMemo(
    () => [
      StarterKit.configure({ link: false }),
      DestinationLink.configure({ openOnClick: false, autolink: true }),
      Markdown,
      TableKit,
      LocalImage.configure({
        resolveImage: (src: string) => resolveRef.current(src),
        missingLabel,
      }),
      TaskList,
      TaskItem.configure({
        a11y: {
          checkboxLabel: (node) =>
            node.textContent
              ? translate.current('knowledge.editor.taskCheckbox', { item: node.textContent })
              : translate.current('knowledge.editor.taskCheckboxEmpty'),
        },
      }),
    ],
    [missingLabel],
  )

  const editor = useEditor({
    extensions,
    content: value,
    contentType: 'markdown',
    editable: true,
    shouldRerenderOnTransaction: true,
    editorProps: {
      attributes: {
        role: 'textbox',
        'aria-multiline': 'true',
        'aria-label': label,
        spellcheck: 'true',
        class: 'kb-visual-prose',
      },
    },
    onUpdate: ({ editor: next }) => {
      if (!lossless.current) return
      const markdown = serializeMarkdown(next, original.current)
      last.current = markdown
      onChangeRef.current(markdown)
    },
  })

  useEffect(() => {
    if (!editor || editor.isDestroyed) return
    if (value !== last.current) {
      last.current = value
      editor.commands.setContent(value, { contentType: 'markdown', emitUpdate: false })
    } else if (original.current !== value) return
    original.current = value
    lossless.current = keepsMeaning(editor, value)
    if (!lossless.current) unsupportedRef.current(value)
  }, [editor, value])

  useEffect(() => {
    if (editor && !editor.isDestroyed && autoFocus) focused(editor).run()
  }, [editor, autoFocus])

  const insertImages = async (files: File[]) => {
    if (!editor || uploading || files.length === 0) return
    setUploading(true)
    uploadingRef.current?.(true)
    try {
      for (const file of files) {
        const src = await uploadRef.current(file)
        if (!src) continue
        const alt = file.name.replace(/\.[^.]+$/, '')
        focused(editor).setImage({ src, alt }).run()
      }
    } finally {
      setUploading(false)
      uploadingRef.current?.(false)
    }
  }

  const imageFiles = (data: DataTransfer | null) => {
    if (!data) return []
    return Array.from(data.files ?? []).filter(isImageFile)
  }

  const onPaste = (e: ClipboardEvent<HTMLDivElement>) => {
    const files = imageFiles(e.clipboardData)
    if (files.length === 0) return
    e.preventDefault()
    void insertImages(files)
  }

  const onDrop = (e: DragEvent<HTMLDivElement>) => {
    const files = imageFiles(e.dataTransfer)
    if (files.length === 0) return
    e.preventDefault()
    void insertImages(files)
  }

  const pickImage = (e: ChangeEvent<HTMLInputElement>) => {
    const files = Array.from(e.target.files ?? []).filter(isImageFile)
    e.target.value = ''
    void insertImages(files)
  }

  const link = () => {
    if (!editor) return
    const href = window.prompt(t('knowledge.editor.linkPrompt'), 'https://')?.trim()
    if (!href) return
    if (editor.state.selection.empty) {
      focused(editor)
        .insertContent({ type: 'text', text: href, marks: [{ type: 'link', attrs: { href } }] })
        .run()
    } else {
      focused(editor).extendMarkRange('link').setLink({ href }).run()
    }
  }

  const linkGlyph = '↗'
  const tools = [
    {
      key: 'bold',
      label: t('knowledge.editor.bold'),
      glyph: 'B',
      active: editor?.isActive('bold') ?? false,
      run: () => (editor && focused(editor))?.toggleBold().run(),
      className: 'kb-visual-glyph-bold',
    },
    {
      key: 'italic',
      label: t('knowledge.editor.italic'),
      glyph: 'I',
      active: editor?.isActive('italic') ?? false,
      run: () => (editor && focused(editor))?.toggleItalic().run(),
      className: 'kb-visual-glyph-italic',
    },
    {
      key: 'heading',
      label: t('knowledge.editor.heading'),
      glyph: 'H',
      active: editor?.isActive('heading', { level: 2 }) ?? false,
      run: () => (editor && focused(editor))?.toggleHeading({ level: 2 }).run(),
      className: 'kb-visual-glyph-heading',
    },
    {
      key: 'list',
      label: t('knowledge.editor.list'),
      glyph: '•',
      active: editor?.isActive('bulletList') ?? false,
      run: () => (editor && focused(editor))?.toggleBulletList().run(),
      className: '',
    },
    {
      key: 'checklist',
      label: t('knowledge.editor.checklist'),
      glyph: '☐',
      active: editor?.isActive('taskList') ?? false,
      run: () => (editor && focused(editor))?.toggleTaskList().run(),
      className: '',
    },
    {
      key: 'quote',
      label: t('knowledge.editor.quote'),
      glyph: '❝',
      active: editor?.isActive('blockquote') ?? false,
      run: () => (editor && focused(editor))?.toggleBlockquote().run(),
      className: '',
    },
    {
      key: 'code',
      label: t('knowledge.editor.codeBlock'),
      glyph: '</>',
      active: editor?.isActive('codeBlock') ?? false,
      run: () => (editor && focused(editor))?.toggleCodeBlock().run(),
      className: 'kb-visual-glyph-code',
    },
    {
      key: 'table',
      label: t('knowledge.editor.table'),
      glyph: '▦',
      active: editor?.isActive('table') ?? false,
      run: () => (editor && focused(editor))?.insertTable({ rows: 3, cols: 3, withHeaderRow: true }).run(),
      className: '',
    },
  ]

  return (
    <div className="kb-visual" onPasteCapture={onPaste} onDropCapture={onDrop}>
      <div className="kb-visual-toolbar" role="toolbar" aria-label={t('knowledge.editor.toolbar')}>
        {tools.map((tool) => (
          <Button
            key={tool.key}
            variant="ghost"
            size="sm"
            className="kb-visual-tool"
            aria-label={tool.label}
            aria-pressed={tool.active}
            onClick={tool.run}
          >
            <span aria-hidden="true" className={`kb-visual-glyph ${tool.className}`}>
              {tool.glyph}
            </span>
          </Button>
        ))}
        <Button
          variant="ghost"
          size="sm"
          className="kb-visual-tool"
          aria-label={t('knowledge.editor.link')}
          aria-pressed={editor?.isActive('link') ?? false}
          onClick={link}
        >
          <span aria-hidden="true" className="kb-visual-glyph">
            {linkGlyph}
          </span>
        </Button>
        <Button
          variant="ghost"
          size="sm"
          className="kb-visual-tool"
          icon="upload"
          aria-label={t('knowledge.editor.image')}
          loading={uploading}
          onClick={() => fileInput.current?.click()}
        />
        <Input
          ref={fileInput}
          className="kb-visual-file"
          type="file"
          accept="image/png,image/jpeg,image/gif,image/webp,image/avif"
          aria-label={t('knowledge.editor.image')}
          hidden
          onChange={pickImage}
        />
      </div>
      <div className="kb-visual-content">
        <EditorContent editor={editor} />
      </div>
    </div>
  )
}

import { mergeAttributes } from '@tiptap/core'
import { Image } from '@tiptap/extension-image'
import { Link } from '@tiptap/extension-link'
import { TaskItem, TaskList } from '@tiptap/extension-list'
import { TableKit } from '@tiptap/extension-table'
import { Markdown } from '@tiptap/markdown'
import { type Editor, EditorContent, useEditor } from '@tiptap/react'
import { StarterKit } from '@tiptap/starter-kit'
import {
  type ChangeEvent,
  type ClipboardEvent,
  type DragEvent,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react'
import { useT } from '../i18n'
import { type EditorTool, EditorToolbar } from '../textEditing/EditorToolbar'
import { LinkBox } from '../textEditing/LinkBox'
import { Input } from '../ui/Input'
import { barsOver } from './editorBars'
import {
  acceptsAddress,
  boxAround,
  canLink,
  type LinkTarget,
  LinkTargetMark,
  linkTarget,
  markTarget,
  removeLink,
  saveLink,
} from './links'
import { READING_BLOCKS, READING_LINK, READING_TASK, READING_TASK_LIST, ReadingLook, ReadingTable } from './readingLook'
import { sameMarkdown } from './sameMarkdown'
import './prose.css'
import './VisualEditor.css'

const CARET_ROOM = 5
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
  const content = useRef<HTMLDivElement>(null)
  const [uploading, setUploading] = useState(false)
  const linkButton = useRef<HTMLButtonElement>(null)
  const [linking, setLinking] = useState<LinkTarget | null>(null)

  const extensions = useMemo(
    () => [
      StarterKit.configure({ link: false, ...READING_BLOCKS }),
      DestinationLink.configure({ openOnClick: false, autolink: true, ...READING_LINK }),
      Markdown,
      TableKit.configure({ table: false }),
      ReadingTable.configure({ View: null }),
      ReadingLook,
      LinkTargetMark,
      LocalImage.configure({
        resolveImage: (src: string) => resolveRef.current(src),
        missingLabel,
      }),
      TaskList.configure(READING_TASK_LIST),
      TaskItem.configure({
        ...READING_TASK,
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

  const pinned = useMemo(() => {
    const over = () => (content.current ? barsOver(content.current) : { top: 0, bottom: 0 })
    return {
      left: CARET_ROOM,
      right: CARET_ROOM,
      get top() {
        return over().top + CARET_ROOM
      },
      get bottom() {
        return over().bottom + CARET_ROOM
      },
    }
  }, [])

  const editor = useEditor({
    extensions,
    content: value,
    contentType: 'markdown',
    editable: true,
    shouldRerenderOnTransaction: true,
    editorProps: {
      scrollThreshold: pinned,
      scrollMargin: pinned,
      attributes: {
        role: 'textbox',
        'aria-multiline': 'true',
        'aria-label': label,
        spellcheck: 'true',
        class: 'ui-prose kb-visual-prose',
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

  useEffect(() => {
    if (!editor || !linking) return
    markTarget(editor, linking)
    return () => markTarget(editor, null)
  }, [editor, linking])

  const closeLink = useCallback(
    (refocus: boolean) => {
      setLinking(null)
      if (refocus) editor?.view.focus()
    },
    [editor],
  )
  const aroundLink = useCallback(
    () => (editor && linking ? boxAround(editor, linking) : { top: 0, left: 0, width: 0, height: 0 }),
    [editor, linking],
  )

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

  const openLink = () => {
    if (!editor) return
    if (linking) closeLink(true)
    else setLinking(linkTarget(editor))
  }

  const finishLink = (change: (on: Editor, target: LinkTarget) => void) => {
    if (!editor || !linking) return
    setLinking(null)
    change(editor, linking)
  }

  const at = (name: string) => editor?.isActive(name) ?? false
  const tool = (name: 'bold' | 'italic' | 'heading' | 'list' | 'checklist' | 'quote' | 'table' | 'link' | 'image') => ({
    name,
    icon: name,
    label: t(`knowledge.editor.${name}`),
  })
  const edit = (change: (chain: ReturnType<typeof focused>) => ReturnType<typeof focused>) => () => {
    if (editor) change(focused(editor)).run()
  }
  const inHeading = at('heading')
  const groups: EditorTool[][] = [
    [
      { ...tool('bold'), pressed: at('bold'), run: edit((c) => c.toggleBold()) },
      { ...tool('italic'), pressed: at('italic'), run: edit((c) => c.toggleItalic()) },
    ],
    [
      {
        ...tool('heading'),
        pressed: inHeading,
        run: edit((c) => (inHeading ? c.setParagraph() : c.setHeading({ level: 2 }))),
      },
      { ...tool('list'), pressed: at('bulletList'), run: edit((c) => c.toggleBulletList()) },
      { ...tool('checklist'), pressed: at('taskList'), run: edit((c) => c.toggleTaskList()) },
      { ...tool('quote'), pressed: at('blockquote'), run: edit((c) => c.toggleBlockquote()) },
    ],
    [
      {
        name: 'code',
        icon: 'code',
        label: t('knowledge.editor.codeBlock'),
        pressed: at('codeBlock'),
        run: edit((c) => c.toggleCodeBlock()),
      },
      { ...tool('table'), run: edit((c) => c.insertTable({ rows: 3, cols: 3, withHeaderRow: true })) },
    ],
    [
      {
        ...tool('link'),
        pressed: at('link'),
        busy: uploading,
        disabled: !editor || !canLink(editor),
        box: { open: linking !== null, button: linkButton },
        run: openLink,
      },
      { ...tool('image'), busy: uploading, run: () => fileInput.current?.click() },
    ],
  ]

  return (
    <>
      <div className="kb-visual" onPasteCapture={onPaste} onDropCapture={onDrop}>
        <EditorToolbar groups={groups} />
        <Input
          ref={fileInput}
          className="kb-visual-file"
          type="file"
          accept="image/png,image/jpeg,image/gif,image/webp,image/avif"
          aria-label={t('knowledge.editor.image')}
          hidden
          onChange={pickImage}
        />
        <div ref={content} className="kb-visual-content">
          <EditorContent editor={editor} />
        </div>
      </div>
      {linking && (
        <LinkBox
          address={linking.href}
          asksText={linking.href === null && linking.selection.empty}
          accepts={acceptsAddress}
          anchor={content}
          button={linkButton}
          around={aroundLink}
          onSave={(address, text) => finishLink((on, target) => saveLink(on, target, address, text))}
          onRemove={() => finishLink(removeLink)}
          onClose={closeLink}
        />
      )}
    </>
  )
}

import { Fragment, type ReactNode, useRef } from 'react'
import { isGroup, type LayoutNode, resize, type SplitNode } from './layout'
import type { ChangeFn } from './Pane'
import { Resizer } from './Resizer'

const keyOf = (n: LayoutNode): string => (isGroup(n) ? n.group : keyOf(n.children[0]))

export function Split({
  node,
  path,
  change,
  renderChild,
}: {
  node: SplitNode
  path: number[]
  change: ChangeFn
  renderChild: (child: LayoutNode, index: number) => ReactNode
}) {
  const box = useRef<HTMLDivElement>(null)
  return (
    <div ref={box} className="desk-split" data-axis={node.split}>
      {node.children.map((child, i) => (
        <Fragment key={keyOf(child)}>
          {i > 0 && (
            <Resizer
              axis={node.split}
              sizes={node.sizes}
              index={i - 1}
              container={box}
              onResize={(sizes) => change((l) => resize(l, path, sizes))}
            />
          )}
          <div className="desk-cell" style={{ flexGrow: node.sizes[i] }}>
            {renderChild(child, i)}
          </div>
        </Fragment>
      ))}
    </div>
  )
}

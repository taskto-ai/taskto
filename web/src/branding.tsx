import { createContext, type ReactNode, useContext, useEffect, useState } from 'react'
import type { Branding } from './api.gen'
import { useLoad } from './load'

export const defaultBrand = { name: 'taskto.ai', icon_url: '' }

const BrandContext = createContext<{
  brand: Branding
  setBrand: (brand: Branding) => void
  error: string | null
  retry: () => void
} | null>(null)

async function loadBrand(): Promise<Branding> {
  const response = await fetch('/api/branding', { credentials: 'omit' })
  if (!response.ok) throw new Error()
  return response.json()
}

export function BrandProvider({ children }: { children: ReactNode }) {
  const { data, error, reload } = useLoad(loadBrand, [])
  const [saved, setBrand] = useState<Branding>()
  const brand = saved ?? data ?? defaultBrand
  useEffect(() => {
    const link = document.querySelector<HTMLLinkElement>('link[rel="icon"]')
    if (!link || !brand.icon_url) return
    const { href, type } = link
    link.type = 'image/png'
    link.href = `${brand.icon_url}?size=32`
    return () => {
      link.type = type
      link.href = href
    }
  }, [brand.icon_url])
  return <BrandContext.Provider value={{ brand, setBrand, error, retry: reload }}>{children}</BrandContext.Provider>
}

export const useBrandSettings = () => useContext(BrandContext)
export const useBrand = () => useBrandSettings()?.brand ?? defaultBrand

import { createContext, type ReactNode, useContext, useEffect, useState } from 'react'
import { readPublicBranding } from './api'
import type { Branding } from './api.gen'
import { useLoad } from './load'
import { BRAND } from './shell/nav'
import { initials } from './ui/Avatar'
import './BrandLogo.css'

export const defaultBrand = { name: BRAND, icon_url: '' }

const ICONS = '/api/branding/icon/'
const metaTag = (name: string) => document.querySelector<HTMLMetaElement>(`meta[name="${name}"]`)
const linkTag = (rel: string) => document.querySelector<HTMLLinkElement>(`link[rel="${rel}"]`)

function pageBrand(): Branding {
  const icon = linkTag('icon')?.getAttribute('href') ?? ''
  return {
    name: metaTag('application-name')?.content || defaultBrand.name,
    icon_url: icon.startsWith(ICONS) ? icon.split('?')[0] : '',
  }
}

function markPage({ name, icon_url: icon }: Branding) {
  const favicon = linkTag('icon')
  if (favicon) {
    favicon.type = icon ? 'image/png' : 'image/svg+xml'
    favicon.href = icon ? `${icon}?size=32` : '/icons/icon.svg'
  }
  const touch = linkTag('apple-touch-icon')
  if (touch) touch.href = icon ? `${icon}?size=180` : '/icons/apple-touch-icon.png'
  const app = metaTag('application-name')
  if (app) app.content = name
  const home = metaTag('apple-mobile-web-app-title')
  if (home) home.content = name === defaultBrand.name ? 'taskto' : name
}

async function tellWorker() {
  const registration = await navigator.serviceWorker?.getRegistration()
  registration?.active?.postMessage({ type: 'BRAND' })
}

const BrandContext = createContext<{
  brand: Branding
  setBrand: (brand: Branding) => void
  error: string | null
  retry: () => void
} | null>(null)

export function BrandProvider({ children }: { children: ReactNode }) {
  const { data, error, reload } = useLoad(readPublicBranding, [])
  const [saved, setBrand] = useState<Branding>()
  const [initial] = useState(pageBrand)
  const known = saved ?? data
  const brand = known ?? initial
  useEffect(() => markPage(brand), [brand])
  useEffect(() => {
    if (known) void tellWorker().catch(() => {})
  }, [known])
  return <BrandContext.Provider value={{ brand, setBrand, error, retry: reload }}>{children}</BrandContext.Provider>
}

export const useBrandSettings = () => useContext(BrandContext)
export const useBrand = () => useBrandSettings()?.brand ?? defaultBrand

const WORD =
  'M87.72 42.72L82.52 42.72Q79.20 42.72 77.64 41.18Q76.08 39.64 76.08 36.28L76.08 36.28L76.08 25.76L72.64 25.76L72.64 21.28L76.08 21.28L76.08 16.24L82.08 16.24L82.08 21.28L87.72 21.28L87.72 25.76L82.08 25.76L82.08 35.56Q82.08 37.12 82.74 37.68Q83.40 38.24 84.72 38.24L84.72 38.24L87.72 38.24L87.72 42.72ZM96.08 43.20L96.08 43.20Q92.76 43.20 90.66 41.66Q88.56 40.12 88.56 37.36L88.56 37.36Q88.56 34.52 90.34 32.98Q92.12 31.44 95.60 30.72L95.60 30.72L102.52 29.36Q102.52 27.28 101.58 26.22Q100.64 25.16 98.88 25.16L98.88 25.16Q97.16 25.16 96.20 25.94Q95.24 26.72 94.96 28.24L94.96 28.24L88.92 27.96Q89.52 24.44 92.10 22.62Q94.68 20.80 98.88 20.80L98.88 20.80Q103.68 20.80 106.10 23.08Q108.52 25.36 108.52 29.76L108.52 29.76L108.52 37.08Q108.52 38 108.82 38.30Q109.12 38.60 109.72 38.60L109.72 38.60L110.32 38.60L110.32 42.72Q110.04 42.80 109.42 42.88Q108.80 42.96 108.20 42.96L108.20 42.96Q106.92 42.96 105.82 42.52Q104.72 42.08 104.04 41L104.04 41Q103.64 40.40 103.48 39.48L103.48 39.48Q103.08 40.24 102.48 40.92L102.48 40.92Q101.44 42 99.82 42.60Q98.20 43.20 96.08 43.20ZM97.52 39.08L97.52 39.08Q99 39.08 100.12 38.50Q101.24 37.92 101.88 36.80Q102.52 35.68 102.52 34.16L102.52 34.16L102.52 33.12L97.64 34.16Q96.20 34.44 95.46 35.10Q94.72 35.76 94.72 36.80L94.72 36.80Q94.72 37.88 95.44 38.48Q96.16 39.08 97.52 39.08ZM120.84 43.20L120.84 43.20Q117.36 43.20 115.14 42.26Q112.92 41.32 111.80 39.70Q110.68 38.08 110.52 35.96L110.52 35.96L116.60 35.76Q116.88 37.28 117.84 38.12Q118.80 38.96 120.84 38.96L120.84 38.96Q122.44 38.96 123.30 38.42Q124.16 37.88 124.16 36.80L124.16 36.80Q124.16 36.12 123.84 35.68Q123.52 35.24 122.60 34.90Q121.68 34.56 119.88 34.28L119.88 34.28Q116.52 33.68 114.62 32.86Q112.72 32.04 111.94 30.78Q111.16 29.52 111.16 27.68L111.16 27.68Q111.16 24.60 113.56 22.70Q115.96 20.80 120.72 20.80L120.72 20.80Q123.96 20.80 126.02 21.76Q128.08 22.72 129.14 24.40Q130.20 26.08 130.36 28.16L130.36 28.16L124.36 28.40Q124.32 27.40 123.90 26.64Q123.48 25.88 122.68 25.46Q121.88 25.04 120.64 25.04L120.64 25.04Q119.04 25.04 118.20 25.70Q117.36 26.36 117.36 27.44L117.36 27.44Q117.36 28.24 117.70 28.74Q118.04 29.24 118.90 29.56Q119.76 29.88 121.20 30.08L121.20 30.08Q124.60 30.56 126.60 31.40Q128.60 32.24 129.46 33.54Q130.32 34.84 130.32 36.72L130.32 36.72Q130.32 39.84 127.78 41.52Q125.24 43.20 120.84 43.20ZM138.68 42.72L132.68 42.72L132.68 14.32L138.68 14.32L138.68 30.08L146.64 21.28L153.84 21.28L145.52 30.12L154.08 42.72L147.52 42.72L141.64 33.52L138.68 36.68L138.68 42.72ZM169.32 42.72L164.12 42.72Q160.80 42.72 159.24 41.18Q157.68 39.64 157.68 36.28L157.68 36.28L157.68 25.76L154.24 25.76L154.24 21.28L157.68 21.28L157.68 16.24L163.68 16.24L163.68 21.28L169.32 21.28L169.32 25.76L163.68 25.76L163.68 35.56Q163.68 37.12 164.34 37.68Q165.00 38.24 166.32 38.24L166.32 38.24L169.32 38.24L169.32 42.72ZM180.80 43.20L180.80 43.20Q177.52 43.20 175.08 41.82Q172.64 40.44 171.28 37.92Q169.92 35.40 169.92 32L169.92 32Q169.92 28.60 171.28 26.10Q172.64 23.60 175.08 22.20Q177.52 20.80 180.80 20.80L180.80 20.80Q184.08 20.80 186.52 22.20Q188.96 23.60 190.32 26.10Q191.68 28.60 191.68 32L191.68 32Q191.68 35.40 190.32 37.92Q188.96 40.44 186.52 41.82Q184.08 43.20 180.80 43.20ZM180.80 38.60L180.80 38.60Q183.04 38.60 184.28 36.86Q185.52 35.12 185.52 32L185.52 32Q185.52 28.88 184.28 27.14Q183.04 25.40 180.80 25.40L180.80 25.40Q178.56 25.40 177.32 27.14Q176.08 28.88 176.08 32L176.08 32Q176.08 35.12 177.32 36.86Q178.56 38.60 180.80 38.60Z'
const AI =
  'M199.76 42.72L193.24 42.72L193.24 36.60L199.76 36.60L199.76 42.72ZM208.80 43.20L208.80 43.20Q205.48 43.20 203.38 41.66Q201.28 40.12 201.28 37.36L201.28 37.36Q201.28 34.52 203.06 32.98Q204.84 31.44 208.32 30.72L208.32 30.72L215.24 29.36Q215.24 27.28 214.30 26.22Q213.36 25.16 211.60 25.16L211.60 25.16Q209.88 25.16 208.92 25.94Q207.96 26.72 207.68 28.24L207.68 28.24L201.64 27.96Q202.24 24.44 204.82 22.62Q207.40 20.80 211.60 20.80L211.60 20.80Q216.40 20.80 218.82 23.08Q221.24 25.36 221.24 29.76L221.24 29.76L221.24 37.08Q221.24 38 221.54 38.30Q221.84 38.60 222.44 38.60L222.44 38.60L223.04 38.60L223.04 42.72Q222.76 42.80 222.14 42.88Q221.52 42.96 220.92 42.96L220.92 42.96Q219.64 42.96 218.54 42.52Q217.44 42.08 216.76 41L216.76 41Q216.36 40.40 216.20 39.48L216.20 39.48Q215.80 40.24 215.20 40.92L215.20 40.92Q214.16 42 212.54 42.60Q210.92 43.20 208.80 43.20ZM210.24 39.08L210.24 39.08Q211.72 39.08 212.84 38.50Q213.96 37.92 214.60 36.80Q215.24 35.68 215.24 34.16L215.24 34.16L215.24 33.12L210.36 34.16Q208.92 34.44 208.18 35.10Q207.44 35.76 207.44 36.80L207.44 36.80Q207.44 37.88 208.16 38.48Q208.88 39.08 210.24 39.08ZM230.48 42.72L224.48 42.72L224.48 21.28L230.48 21.28L230.48 42.72ZM230.56 18.64L224.36 18.64L224.36 13.84L230.56 13.84L230.56 18.64Z'

export function BrandLogo({ height, compact }: { height?: string; compact?: boolean }) {
  const { name, icon_url: icon } = useBrand()
  if (icon || name !== defaultBrand.name) {
    return (
      <span className="ui-brand" role="img" aria-label={name} title={name} data-compact={compact || undefined}>
        {icon && <img alt="" src={icon} style={{ blockSize: height ?? 'var(--logo-height)' }} />}
        {!compact && <bdi>{name}</bdi>}
        {compact && !icon && <bdi>{initials(name)}</bdi>}
      </span>
    )
  }
  return (
    <svg
      className="tt-logo"
      style={height ? { blockSize: height } : undefined}
      viewBox="0 0 238 64"
      preserveAspectRatio="xMinYMid slice"
      role="img"
      aria-label={name}
      focusable="false"
    >
      <g fill="none" stroke="currentColor" strokeWidth="8" strokeLinecap="round" strokeLinejoin="round">
        <path d="M8 32h22" />
        <path d="M24 22l10 10-10 10" />
      </g>
      <circle className="tt-logo-dot" cx="51" cy="32" r="9" />
      <path d={WORD} fill="currentColor" />
      <path className="tt-logo-dot" d={AI} />
    </svg>
  )
}

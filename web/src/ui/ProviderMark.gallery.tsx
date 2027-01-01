import { CLI_PRODUCTS, type CliName } from '../api'
import { Specimen } from './GalleryParts'
import { AgentMark, AgentName } from './providerMarks/ProviderMark'

export const title = 'ProviderMark'

const AGENTS = Object.keys(CLI_PRODUCTS) as CliName[]

export default function ProviderMarkGallery() {
  return (
    <>
      <Specimen caption="20">
        {AGENTS.map((cli) => (
          <AgentMark key={cli} cli={cli} />
        ))}
      </Specimen>
      <Specimen caption="16">
        {AGENTS.map((cli) => (
          <AgentName key={cli} cli={cli}>
            {CLI_PRODUCTS[cli]}
          </AgentName>
        ))}
      </Specimen>
    </>
  )
}

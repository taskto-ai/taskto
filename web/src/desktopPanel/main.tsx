import '../ui/index.css'
import '@fontsource-variable/bricolage-grotesque/wght.css'
import '@fontsource-variable/inter/wght.css'
import '@fontsource-variable/jetbrains-mono/wght.css'
import '../styles.css'
import { appBridge } from './bridge'
import { start } from './start'

const root = document.getElementById('root')
if (!root) throw new Error('index.html has no #root element')

start(root, appBridge)

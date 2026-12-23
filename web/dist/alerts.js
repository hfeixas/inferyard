// Alerts: where to say that a name can't answer, and what else can watch this gateway.
import { $, ago, api, code, dialog, h, page, pane, sheet, toast } from './ui.js'

let at = null, secret = '', wrong = '', busy = false

const bell = () => {
  const bad = at?.last?.error
  $('bell').classList.toggle('bad', !!bad)
  $('bell').setAttribute('aria-label', bad ? 'Alerts. The last one didn’t arrive.' : at?.url ? 'Alerts, on' : 'Alerts, off')
  $('bell').title = bad ? 'The last alert didn’t arrive' : at?.url ? 'Alerts are on' : 'Alerts are off'
}
export const readAlerts = async () => { at = await api('GET', '/tell'); bell() }

const again = () => { bell(); page.render() }
async function save(test) {
  wrong = ''; busy = true; again()
  const was = at
  try {
    at = await api('PUT', '/tell', { url: $('tellurl').value.trim(), models: $('tellmodels').checked, noLimits: !$('telllimits').checked })
    if (test) { at = await api('POST', '/tell'); toast('Sent. It should be there now.') } else {
      dialog.close()
      toast(at.url ? 'Saved' : 'Alerts are off', was.url && was.url !== at.url ? async () => { at = await api('PUT', '/tell', { url: was.url, models: was.models, noLimits: was.noLimits }); bell() } : undefined)
    }
  } catch (e) { wrong = e.message; await readAlerts().catch(() => {}) }
  busy = false; again()
}

const scrape = (key) => `scrape_configs:\n  - job_name: inferyard${location.protocol === 'https:' ? '\n    scheme: https' : ''}\n    authorization:\n      credentials: ${key}\n    static_configs:\n      - targets: ['${location.host}']`

function draw() {
  const last = at.last
  return pane({ title: 'Alerts', sub: 'Hear it when a name can’t answer or is on its fallback, when it is back, when a limit is nearly used up, and when a cloud is about to stop a model you use.', save: () => save(),
    body: [
      h('.stack.close', h('label', 'Send a message to', h('input', { id: 'tellurl', type: 'url', value: at.url, placeholder: 'https://hooks.slack.com/services/…', autocomplete: 'off', spellcheck: 'false', 'aria-describedby': 'tellhint tellerr', 'aria-invalid': wrong ? 'true' : false })),
        h('p.err', { id: 'tellerr', role: 'alert' }, wrong || (last?.error ? `The last message didn’t arrive (${ago(last.at)}): ${last.error}.` : '')),
        h('p.small.soft', { id: 'tellhint' }, 'A webhook from Slack, Discord, Google Chat or Mattermost, or a topic on ntfy.sh for your phone. Any other address gets the changes as JSON.'),
        h('label.check', h('input', { id: 'telllimits', type: 'checkbox', checked: !at.noLimits }), h('span', 'Tell me about limits', h('small.soft', { style: { display: 'block' } }, 'Once when four fifths of a day’s or a month’s limit are used, once when it is reached, and three days before a key ends.'))),
        h('label.check', h('input', { id: 'tellmodels', type: 'checkbox', checked: at.models }), h('span', 'Tell me about every model too', h('small.soft', { style: { display: 'block' } }, 'Also those that no name uses. One you stop using here isn’t news.'))),
        h('p.small.soft', 'A change has to last 30 seconds before anyone is told, so a restart makes no noise.', last && !last.error ? ` The last message was sent ${ago(last.at)}.` : '')),
      h('details.more', { 'data-key': 'prometheus' }, h('summary', 'Graphs with Prometheus'), h('.stack.close', h('p.small.soft', 'Requests, tokens, waiting times and what is up, at ', h('code', '/metrics'), '. Add this to prometheus.yml. Any key without limits can read it.'),
        code(scrape(secret || 'YOUR_KEY'), secret ? undefined : async () => {
          try { secret = (await api('POST', '/keys', { name: 'Prometheus' })).secret } catch (e) { return toast(e.message) }
          try { await navigator.clipboard.writeText(scrape(secret)); toast('Copied, with a key named Prometheus') } catch { toast('The key is made. Copy the settings now.') }
          page.load().catch(() => {}); page.render()
        }, secret ? 'Copy' : 'Make a key and copy')))],
    foot: [h('button.main', { type: 'submit', disabled: busy }, 'Save'), h('button', { type: 'button', disabled: busy, onclick: () => save(true) }, 'Save and send a test')] })
}

export async function alerts() {
  secret = wrong = ''
  try { await readAlerts() } catch (e) { return toast(e.message) }
  sheet(draw, { live: true })
}

import { defineComponent, h } from 'vue'
import { createMemoryHistory, createRouter, type Router } from 'vue-router'

const Blank = defineComponent({ render: () => h('div') })

/** A memory router already at /hosted (with `query`), for mounting HostedView directly in a test. */
export async function hostedRouter(query: Record<string, string> = {}): Promise<Router> {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/hosted', component: Blank },
      { path: '/:rest(.*)*', component: Blank }
    ]
  })
  await router.push({ path: '/hosted', query })
  await router.isReady()
  return router
}

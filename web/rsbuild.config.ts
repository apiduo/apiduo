import path from 'node:path'
import { fileURLToPath } from 'node:url'

/* APIDUO:plaza-prefetch:BEGIN */
import { defineConfig, loadEnv, type RsbuildPluginAPI } from '@rsbuild/core'
/* APIDUO:plaza-prefetch:END */
import { pluginReact } from '@rsbuild/plugin-react'
import { pluginTailwindcss } from '@rsbuild/plugin-tailwindcss'
import { tanstackRouter } from '@tanstack/router-plugin/rspack'

const __dirname = path.dirname(fileURLToPath(import.meta.url))

export default defineConfig(({ envMode }) => {
  const env = loadEnv({ mode: envMode, prefixes: ['VITE_'] })
  const serverUrl =
    process.env.VITE_REACT_APP_SERVER_URL ||
    env.rawPublicVars.VITE_REACT_APP_SERVER_URL ||
    'http://localhost:3000'

  const isProd = envMode === 'production'
  const devProxy = Object.fromEntries(
    (['/api', '/v1', '/mj', '/pg'] as const).map((key) => [
      key,
      { target: serverUrl, changeOrigin: true },
    ])
  ) as Record<string, { target: string; changeOrigin: boolean }>

  return {
    /* APIDUO:plaza-prefetch:BEGIN */
    plugins: [
      pluginReact(),
      pluginTailwindcss({ optimize: false }),
      {
        name: 'pricing-locale-hints',
        setup(api: RsbuildPluginAPI) {
          if (!isProd) return
          api.modifyHTML((html, { compilation }) => {
            const files: Record<string, string[]> = {}
            for (const [name, chunk] of compilation.namedChunks) {
              const locale = name.match(
                /^locale-([a-z]{2}(?:-TW)?)(?:-apiduo)?$/
              )
              if (!locale) continue
              const key = locale[1].toLowerCase()
              for (const file of chunk.files) {
                if (!/^static\/[\w./-]+\.js$/.test(file)) continue
                files[key] ??= []
                files[key].push(`/${file}`)
              }
            }
            return html.replace('/* locale-hints */ {}', JSON.stringify(files))
          })
        },
      },
    ],
    /* APIDUO:plaza-prefetch:END */
    // Rsbuild 2: replaces deprecated `performance.chunkSplit` (RSPack 2 aligned)
    splitChunks: {
      preset: 'default',
      cacheGroups: {
        'vendor-react': {
          test: /node_modules[\\/](react|react-dom)[\\/]/,
          name: 'vendor-react',
          chunks: 'all',
          priority: 0,
          enforce: true,
        },
        /* APIDUO:frontend-split:BEGIN */
        // Keep route-only controls and tables out of the initial vendor bundles.
        'vendor-tanstack': {
          test: /node_modules[\\/]@tanstack[\\/](react-query|query-core|react-router|router-core)[\\/]/,
          name: 'vendor-tanstack',
          chunks: 'all',
          priority: 0,
          enforce: true,
        },
        /* APIDUO:frontend-split:END */
      },
    },
    source: {
      entry: {
        index: './src/main.tsx',
      },
    },
    resolve: {
      alias: {
        '@': path.resolve(__dirname, './src'),
      },
    },
    html: {
      template: './index.html',
      favicon: './public/favicon.ico',
    },
    server: {
      host: '0.0.0.0',
      strictPort: false,
      proxy: devProxy,
    },
    output: {
      // Production optimizations
      minify: isProd,
      target: 'web',
      distPath: {
        root: 'dist',
      },
      // Rely on Rsbuild default legalComments ("linked" → per-chunk *.LICENSE.txt) in all modes.
      // Do not set "none" in production: that strips minifier-preserved third-party notices and
      // extracted license files, which some distributions require for open-source compliance.
    },
    performance: {
      // Remove console in production
      removeConsole: isProd ? ['log'] : false,
      buildCache: false,
    },
    tools: {
      rspack: {
        /* APIDUO:frontend-split:BEGIN */
        module: {
          rules: [
            {
              // The public table entry only re-exports components and constants.
              test: /[\\/]src[\\/]components[\\/]data-table[\\/]index\.ts$/,
              sideEffects: false,
            },
            {
              // The icon picker and renderer need variant flags, not catalog descriptions.
              test: /[\\/]@lobehub[\\/]icons[\\/]es[\\/]toc\.json$/,
              issuer: /[\\/]lib[\\/]lobe-icon\.tsx$/,
              type: 'json',
              parser: {
                parse(source: string) {
                  const icons: {
                    id: string
                    param: Record<string, boolean>
                  }[] = JSON.parse(source)
                  return icons.map(({ id, param }) => ({
                    id,
                    param: Object.fromEntries(
                      Object.entries(param).filter(([, enabled]) => enabled)
                    ),
                  }))
                },
              },
            },
          ],
        },
        /* APIDUO:frontend-split:END */
        plugins: [
          tanstackRouter({
            target: 'react',
            // Dev: avoid per-route async chunks (reduces white flash on navigation + faster HMR feedback).
            // Prod: keep route-based code splitting.
            autoCodeSplitting: isProd,
          }),
        ],
      },
    },
  }
})

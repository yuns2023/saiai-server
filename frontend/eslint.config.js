// ESLint 9 flat config. Same rule set as the former .eslintrc.cjs:
// eslint:recommended + vue3-essential + @typescript-eslint/recommended, with
// vue-eslint-parser (TypeScript inside) for every linted file.
import js from '@eslint/js'
import tsPlugin from '@typescript-eslint/eslint-plugin'
import tsParser from '@typescript-eslint/parser'
import vue from 'eslint-plugin-vue'
import globals from 'globals'
import vueParser from 'vue-eslint-parser'

export default [
  {
    // Former .eslintignore (node_modules is ignored by default).
    ignores: ['dist/', '.cache/', '.vite/', 'coverage/', 'vite.config.js', 'vite.config.d.ts']
  },
  {
    files: ['**/*.{vue,js,jsx,cjs,mjs,ts,tsx,cts,mts}']
  },
  js.configs.recommended,
  ...vue.configs['flat/essential'],
  ...tsPlugin.configs['flat/recommended'],
  {
    languageOptions: {
      parser: vueParser,
      parserOptions: {
        parser: tsParser,
        ecmaVersion: 'latest',
        sourceType: 'module',
        extraFileExtensions: ['.vue']
      },
      globals: {
        ...globals.browser,
        ...globals.es2021,
        ...globals.node
      }
    },
    rules: {
      'no-constant-condition': 'off',
      'no-mixed-spaces-and-tabs': 'off',
      'no-useless-escape': 'off',
      'no-unused-vars': 'off',
      '@typescript-eslint/no-unused-vars': [
        'warn',
        { argsIgnorePattern: '^_', varsIgnorePattern: '^_' }
      ],
      '@typescript-eslint/no-empty-object-type': 'off',
      '@typescript-eslint/no-unsafe-function-type': 'off',
      '@typescript-eslint/no-wrapper-object-types': 'off',
      '@typescript-eslint/ban-ts-comment': 'off',
      '@typescript-eslint/no-explicit-any': 'off',
      'vue/multi-word-component-names': 'off',
      'vue/no-use-v-if-with-v-for': 'off'
    }
  }
]

import type { OnNodeAdd } from '../types'
import type { Route } from './orthogonal-router'
import { createContext } from 'react'

export const SchematicModeContext = createContext(false)
export const SchematicRoutesContext = createContext<ReadonlyMap<string, Route> | undefined>(
  undefined,
)

export const SchematicAddContext = createContext<OnNodeAdd | undefined>(undefined)

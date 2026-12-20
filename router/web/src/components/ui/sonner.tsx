"use client"

import {
  CircleCheckIcon,
  InfoIcon,
  Loader2Icon,
  OctagonXIcon,
  TriangleAlertIcon,
} from "lucide-react"
import { Toaster as Sonner, type ToasterProps } from "sonner"

import { app } from "@/state/app.ts"
import { useStore } from "@/state/store.ts"

// Changed from shadcn/ui's source: the theme is the page's own (state/app.ts, the switch under More), not
// next-themes'. Auto follows the system.
const Toaster = ({ ...props }: ToasterProps) => {
  const theme = useStore(app, (s) => s.theme)

  return (
    <Sonner
      theme={theme === "auto" ? "system" : theme}
      className="toaster group"
      icons={{
        success: <CircleCheckIcon className="size-4" />,
        info: <InfoIcon className="size-4" />,
        warning: <TriangleAlertIcon className="size-4" />,
        error: <OctagonXIcon className="size-4" />,
        loading: <Loader2Icon className="size-4 animate-spin" />,
      }}
      style={
        {
          "--normal-bg": "var(--popover)",
          "--normal-text": "var(--popover-foreground)",
          "--normal-border": "var(--border)",
          "--border-radius": "var(--radius)",
        } as React.CSSProperties
      }
      {...props}
    />
  )
}

export { Toaster }

import { cn } from "cn"
import { useWaited } from "@/ui/waited.ts"

// Changed from shadcn/ui's source: a bar in the colour of a word that is on its way (src/look.css --bone), which breathes
// slowly, and goes on from the bar whose place it takes (ui/waited.ts).
function Skeleton({ className, ...props }: React.ComponentProps<"div">) {
  const shape = useWaited<HTMLDivElement>()
  return (
    <div
      ref={shape}
      data-slot="skeleton"
      className={cn("breathe rounded-full bg-(--bone)", className)}
      {...props}
    />
  )
}

export { Skeleton }

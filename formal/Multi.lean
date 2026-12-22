import Scheduler
open Scheduler

-- Keep registering after rejection. Each column reports one attempted
-- registration and the resulting reservation summary, in order.
def trace (r b : Nat) (xs : List Request) : String := Id.run do
  let mut s : Roster := {}
  let mut out := ""
  for x in xs do
    let ok := allowed r b s x
    s := register r b s x
    out := out ++ s!" {if ok then 1 else 0} {s.slots} {s.resident} {s.peak}"
  return out

def main : IO Unit := do
  for r in [0, 1, 2] do
    for b in [1, 7, 9, 10, 11] do
      for i in List.range 3 do
        for j in List.range 3 do
          for n in [0, 1, 4, 5] do
            let a := Request.receiver i
            let c := Request.receiver j
            let t := Request.ordinary n
            let mut row := s!"{r} {b} {i+1} {j+1} {n}"
            for xs in [[a,c,t],[a,t,c],[c,a,t],[c,t,a],[t,a,c],[t,c,a]] do
              row := row ++ trace r b xs
            IO.println row

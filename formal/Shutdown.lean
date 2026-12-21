import Scheduler
open Scheduler

def main : IO Unit := do
  let events : List (String × Action) := [("Q",.quiesce),("D",.cancel),("F",.complete)]
  for a in events do
    for b in events do
      for c in events do
        let mut s := advance {} .start
        let mut line := a.1 ++ b.1 ++ c.1
        for op in [a.2,b.2,c.2] do
          s := advance s op
          let live := s.gate == .accepting
          let cancelled := s.active > 0 && s.gate == .cancelling
          line := line ++ s!" {live}/{s.active}/{cancelled}/{joined s}"
        IO.println line

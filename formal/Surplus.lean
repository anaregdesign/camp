import Scheduler
open Scheduler

def main : IO Unit := do
  for a in List.range 6 do
    for x in List.range 7 do
      for y in List.range 7 do
        IO.println s!"{a} {x} {y} {surplus a (surplus a a x) y}"

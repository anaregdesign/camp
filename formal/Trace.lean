import Scheduler
open Scheduler

def main : IO Unit := do
  for wakeCount in [0,1,2] do
    for more in [false,true] do
      for failed in [false,true] do
        for next in [0,1,2] do
          for retry in [0,1,3] do
            for old in [0,1,4] do
              let start := claim {due := old} 1
              let notified := (List.range wakeCount).foldl (fun s _ => wake s) start
              let s := finish notified start.generation more failed next retry
              let row := (List.range 4).map fun k => if eligible s (k+1) then "1" else "0"
              IO.println (String.join row)

/*
 * bg —— 后台命令的启动回执与状态。
 */
namespace go jmsexec

/**
 * 一个后台命令的启动回执（jmsx_bg_start）。
 *
 * 命令是脱离会话跑的（setsid + nohup），所以堡垒机关掉连接它照样活着。
 * exit_marker 是退出码落地的那个文件 —— 状态检查靠它区分「还在跑」和
 * 「跑完了」。
 */
struct BgStartResult {
  1: optional string asset,
  /** 跑的命令。 */
  2: optional string command,
  /** 输出写在哪。 */
  3: optional string output_path,
  /** 退出码写在哪。 */
  4: optional string exit_marker,
  /** 启动命令的输出。 */
  5: optional string status,
  /** 下一步该做什么。 */
  6: optional string next,
  /** 一句话说明这次答复。 */
  7: optional string note,
  /** 风险分级。 */
  8: optional string risk,
  /** 为什么没跑。 */
  9: optional string blocked,
  /** 后台进程的 pid 标记（setsid 后该 pid 即进程组组长；jmsx_bg_cancel 靠它整组终止）。 */
  10: optional string pid_marker,
}

/**
 * 一个后台命令的状态（jmsx_bg_check）。
 *
 * state：running / success / error / cancelled / timeout（kael 五态）+
 * missing（那个路径上根本没有任务：从未启动，或文件已被 cleanup 清掉）。
 * success/error 时 exit_code 是命令的退出码（字符串，因为它是从机器上的
 * 标记文件里读出来的）。
 *
 * 清理策略（#19）：输出与退出码文件不自动清——running 时它们正被任务
 * 写着，删了会丢输出；任务结束后（success/error 支）由调用方显式带
 * cleanup=true 清理。
 * 没带时 note 会说垃圾在哪，调用方至少知道它存在。
 */
struct BgCheckResult {
  1: optional string asset,
  /** 输出文件的路径。 */
  2: optional string path,
  /** running / success / error / cancelled / timeout（kael 五态）；missing = 这个路径上没有任何标记文件（从未启动，或已被 cleanup 清掉）。 */
  3: optional string state,
  /** 退出码（跑完了才有）。 */
  4: optional string exit_code,
  /** 下一步该做什么。 */
  5: optional string next,
  /** 这次检查是否顺带清掉了输出与退出码文件（cleanup=true 且任务已结束——success/error 支——才为 true）。 */
  6: optional bool cleaned,
  /** 一句话说明这次答复是什么（未清理时垃圾在哪、怎么清，在这里）。 */
  7: optional string note,
  /** 风险分级（cleanup=true 是机器上的写：只读模式拒整个工具、没带 confirm 拒这次调用）。 */
  8: optional string risk,
  /** 为什么没跑（cleanup 没带 confirm 时的拒答语）。 */
  9: optional string blocked,
}

/**
 * 一次后台命令的取消回执（jmsx_bg_cancel）。
 *
 * state：cancelled（已终止并落 143 与 .cancelled 标记）/
 * already_finished（任务早已结束，未动它的 .rc）/ no_marker（没有 pid 标记，
 * 老任务不支持取消）/ still_running（TERM 后 5s 内仍未退出，未确认死亡）。
 */
struct BgCancelResult {
  1: optional string asset,
  2: optional string path,
  3: optional string state,
  4: optional string exit_code,
  5: optional string note,
  6: optional string risk,
  7: optional string blocked,
}

"""Run the three-zone offline acceptance suite against a single station build."""

import argparse
from contextlib import redirect_stdout
from importlib import import_module
import json
import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
from demo import build


# Counts describe the outer sessions. Each can start other local workers.
CASES = (
    ("integrated_route", "从未读私聊到隔离区、算力站和原会话回执", 42, 3),
    ("pair_retry", "通信区配对、冷启动和撤权", 40, 4),
    ("host_files", "两个隔离区、两个通信区和指定算力站", 169, 10),
    ("staged_files", "发送前暂存、同名替换和接收人核验", 60, 5),
    ("offer_files", "隔离区收取 ZIP，跨两次迁移确认领取", 77, 5),
    ("resume", "接收进程重新启动，只取回缺少的块", 72, 2),
    ("upload_resume", "上传中断后只补缺块，取回同一份打包结果", 76, 2),
    ("turns", "迁移后按处理时间核对延迟生成的文件归属", 206, 14),
    ("vm_files", "隔离区把两份私聊附件放入指定客机，停机再取并核对收件人", 57, 2),
)

# Each worktree or target configuration is a separate group. These scripts
# return their combined event and session counts, not per-configuration counts.
ASSISTANT_CASES = (
    ("orca_tool", "助手请求打包，原私聊领取小文件", 43, 1, 1),
    ("orca_tool_large", "助手请求打包，分块传输 650 KiB 附件", 43, 1, 1),
    ("orca_worktree", "七种工作树配置、终端复用和模型切换", 287, 7, 7),
    ("orca_targets", "三种多目标配置、联系人隔离和群聊回退", 165, 3, 3),
)


def scenario_cases(include_all=False):
    """Declarations shared by the runner and the documentation check."""
    cases = [(*case, 1) for case in CASES]
    if include_all:
        cases.extend(ASSISTANT_CASES)
        cases.append(("reattach", "三次重启工作区，续传并按原站任务编号领取 ZIP", 56, 2, 1))
        cases.append(("connection", "空名单、断连提醒、恢复重发和新附件校验", 44, 3, 1))
        cases.append(("assistant_pc", "双助手分站查单与多附件后台领取", 74, 3, 1))
        cases.append(("assistant_stations", "助手列站和选站，换进程后领取二号站任务", 57, 3, 1))
        cases.append(("assistant_folder", "同站分回合查看目录、按成员取件并交还原私聊", 150, 4, 1))
        cases.append(("assistant_put", "双站独立上传，复用站端文件并按指定顺序打包", 105, 3, 1))
        cases.append(("assistant_vm", "查任务并用两个助手分别存取同名客机文件", 84, 2, 1))
        cases.append(("assistant_alias", "同站点两个自定义助手分队列办理附件，重启后原私聊领取", 75, 2, 1))
        cases.append(("assistant_sync", "微信附件经隔离区同步到虚拟机，检查去重、冲突备份与跨会话隔离", 81, 1, 1))
        cases.append(("assistant_toolchain", "双站工具链版本核对、回合任务归属与客机取件", 79, 1, 1))
        cases.append(("assistant_messages", "微信复制重试、群消息确认和原私聊取回算力站打包结果", 143, 1, 1))
        cases.append(("assistant_replies", "核对文件授权、私聊打包、群长答复跨目录接续和成员撤权", 138, 10, 1))
        cases.append(("assistant_multi_get", "二号站多件取回，分两次迁移私聊领取与确认", 84, 5, 1))
        cases.append(("assistant_image_batch", "二号站批量转图，跨目录逆序私聊领取", 68, 4, 1))
        cases.append(("assistant_webp", "二号站 WebP 入件与透明度核对", 68, 4, 1))
        cases.append(("assistant_mode", "二号站打包后暂停投递，迁移整机并由原联系人领回", 62, 4, 1))
        cases.append(("assistant_components", "关停组件后两次迁移，原联系人领回二号站的 ZIP", 116, 5, 1))
        cases.append(("assistant_policy", "二号站过期、续期和恢复任务授权后交付原私聊", 94, 4, 1))
        cases.append(("assistant_handoff", "二号站成果已取回，助手答复前迁移整机", 64, 4, 1))
        cases.append(("assistant_deferred", "二号站先等待任务完成，再显式取回 ZIP 并迁移整机", 75, 4, 1))
        cases.append(("assistant_completed", "助手已答复，在微信首次检查文件前后分别迁移整机", 115, 7, 1))
        cases.append(("assistant_ports", "二号站打包后更换工作区端口、重新配对与原私聊确认", 74, 4, 1))
        cases.append(("assistant_outputs", "二号站 ZIP 副本的普通出件、故障补取与私聊确认", 141, 4, 1))
        cases.append(("assistant_vm_ports", "双站客机端口登记、冲突、停机与私聊确认", 82, 3, 1))
        cases.append(("workspace_resources", "隔离区调额、内存压力、重连与私聊附件校验", 47, 2, 1))
        cases.append(("assistant_scripts", "私聊解包、受控样例核验与后台批次逆序领取", 85, 2, 1))
        cases.append(("bridge_watch", "看守让出与重载后，私聊新增附件交给算力站复核", 48, 3, 1))
        cases.append(("assistant_tail", "正文送达后跨区迁移，仅原私聊领取剩余附件", 63, 4, 1))
        cases.append(("assistant_exec", "二号站核对两个独立项目，原私聊分别领取结果", 107, 1, 1))
        cases.append(("assistant_partial", "首段确认后两次迁移，原私聊继续收取余文与 ZIP", 84, 5, 1))
        cases.append(("assistant_intake", "收件到期清理，两次迁移后按原任务打包并交回", 39, 4, 1))
        cases.append(("assistant_tables", "双助手复核表格与列统计，按原私聊交付 CSV 和 Excel", 74, 5, 1))
        cases.append(("native_targets", "自定义工作树迁移后按原回执收取双助手任务", 98, 8, 1))
        cases.append(("assistant_receipts", "核对失败回执、缩减大预览并取回改名成果", 64, 6, 1))
        cases.append(("assistant_desktop", "从空主机清点资源，按电脑与工作区许可打包交付", 61, 4, 1))
        cases.append(("assistant_join", "两个助手按各自的表格顺序联表，重启后取回分组结果", 56, 3, 1))
        cases.append(("assistant_limits", "大文件仅传摘要，撤权清理失败后重启并重新授权", 56, 4, 1))
        cases.append(("assistant_directory", "二号站生成明细，普通出件随通信区和整机迁移后确认", 73, 4, 1))
        cases.append(("assistant_pending", "两位助手分段回复，微信待发条数随确认和取件变化", 110, 3, 1))
        cases.append(("assistant_poll", "二号站收件、巡检与显式取回，迁移后原私聊确认 ZIP", 64, 3, 1))
        cases.append(("assistant_refusal", "群队列满后跨目录续发拒收提示和二号站的私聊自检答复", 58, 4, 1))
        cases.append(("assistant_recipient", "清理缺少收件人的旧答复，再向第二位联系人交付二号站自检结果", 31, 4, 1))
        cases.append(("assistant_command_reply", "私聊答复和群提示迁移，再把二号站自检结果交回原会话", 134, 4, 1))
        cases.append(("assistant_claim_retry", "二号站 ZIP 发送失败或状态不明，原私聊明确补取并确认", 158, 12, 1))
        cases.append(("assistant_media_archive", "名单同步后取回重试图片，二号站按目录打包并交给原私聊", 50, 3, 1))
        cases.append(("assistant_get_series", "同屏说明跟随 ZIP，二号站分次取件，目录迁移后原私聊领取", 74, 3, 1))
        cases.append(("assistant_get_tree", "工作区分层取回目录，二号站保留同名文件，原私聊只收顶层成果", 57, 3, 1))
        cases.append(("assistant_put_tree", "两站按目录收取微信附件，工作区重启后由二号站换序打包，原私聊领取", 45, 2, 1))
        cases.append(("assistant_role", "复核两个通信区的角色和控制目录，恢复后由原私聊领取算力站成果", 80, 4, 1))
        cases.append(("assistant_filelink", "撤销与补配文件通道，保留文字通信并从二号站一次取回附件", 83, 4, 1))
        cases.append(("assistant_orcalink", "恢复通信转发与配对，隔离区换端口后在原私聊领取二号站成果", 101, 4, 1))
        cases.append(("assistant_heartbeats", "读写通信区心跳，验证状态异常后仍由原私聊领取二号站成果", 85, 3, 1))
        cases.append(("assistant_mode_tree", "核对管理请求、人工暂停和确认序号，两次重启后由原私聊领取二号站成果", 65, 3, 1))
        cases.append(("assistant_pair_cancel", "换机申请、撤销与取消回执，重启后原私聊领取二号站 ZIP", 82, 3, 1))
        cases.append(("assistant_register", "电脑登记与换机，工作区重启后原私聊领取三号站 ZIP", 77, 4, 1))
        cases.append(("assistant_tree_resume", "目录取件遇到写入失败、掉线和校验失败，重启后只补缺件并交付原私聊", 73, 3, 1))
        cases.append(("assistant_host_refresh", "切换微信名单与算力站上限，恢复原配对申请，重新授权后三号站交付私聊 ZIP", 72, 3, 1))
        cases.append(("host_two_pending", "恢复两个通信区的同名待办，分别由原站处理和原私聊确认", 71, 6, 1))
        cases.append(("assistant_resume_reply", "首段待送时迁移三段答复，原私聊逐段确认并领取二号站 ZIP", 99, 8, 1))
        cases.append(("assistant_review", "复核原版私聊和群聊中断窗口，核对候选答复和待收取请求", 192, 24, 1))
        cases.append(("wechat_failure_compare", "私聊和群聊连续发送失败，核对原文归档与一次提示", 104, 24, 1))
        cases.append(("assistant_hidden_output", "二号站生成明细，仅在过程行提到的复核副本经整机迁移后由原私聊确认", 43, 4, 1))
        cases.append(("group_waiting_transfer", "群等待提示经普通整机和通信区迁移，主控确认后原群收取二号站自检结果", 65, 9, 1))
        cases.append(("workspace_files_delivery", "索引副本生成乙区通道清单，跨工作区重启后由原私聊领取一号站 ZIP", 72, 5, 1))
        cases.append(("assistant_job_details", "二号站两项任务分别查到自检说明与失败原因，重启后发回两份短答复", 53, 2, 1))
        cases.append(("wechat_alignment_compare", "私聊失去对齐后提醒、已读基线与收件时间逐项对照", 57, 8, 1))
        cases.append(("wechat_confirmation_clock", "私聊和群聊的识别确认按实际处理时刻计时", 84, 16, 1))
        cases.append(("wechat_group_clock", "群聊限流和超限提示分别核对处理时刻", 45, 8, 1))
        cases.append(("wechat_notice_clock", "私聊无法读取文字时核对提醒间隔和人工模式恢复", 30, 5, 1))
        cases.append(("assistant_archive_budget", "二号站拒绝超长成员，缩短后打包、重开领取并解包", 57, 5, 1))
        cases.append(("wechat_missing_output", "私聊缺件消息发送失败、重开后查看原文和撤销授权", 33, 5, 1))
        cases.append(("assistant_query_cells", "二号站区分 JSON 空串与空值，完整 CSV 保留长表头", 47, 2, 1))
        cases.append(("wechat_hint_transfer", "原群与主控分开收件，连续迁移、失败存档与模型切换后的答复时间", 54, 8, 1))
        cases.append(("assistant_file_results", "核对文件任务说明，领取原 ZIP 再解包，并验证校验失败的回执范围", 84, 7, 1))
        cases.append(("wechat_comm_profiles", "连续四次迁移通讯渠道配置，仅群聊时由原成员收取二号站结果", 77, 5, 1))
        cases.append(("assistant_query_extrema", "按区域查批次和日期范围，工作区重启后由原私聊领取两份 CSV", 56, 3, 1))
        cases.append(("assistant_vm_capacity", "二号站内存预留、后台排队、关机唤醒、撤权和原会话取消", 247, 6, 1))
        cases.append(("assistant_lost_jobs", "冷启动按原请求提示二号站任务结果未知，迁移与撤权后不重发", 184, 10, 1))
        cases.append(("wechat_missing_channel", "私聊首次配属未开文件通道，确认正文后只提示一次，撤权与同号重建隔离", 109, 6, 1))
        cases.append(("wechat_group_restart", "群消息中断时只通知主控，重开与迁移不重发", 103, 15, 1))
        cases.append(("wechat_group_mention", "群提及滚出画面后提醒主控，跨目录迁移并复核名单变更", 136, 18, 1))
        cases.append(("workspace_file_service_replay", "文件服务异常与私聊附件独立恢复，重试成功后再迁移", 93, 8, 1))
        cases.append(("wechat_group_delivery", "群中断提示与漏读提及分别核对重试、存档和失败提醒", 185, 23, 1))
        cases.append(("assistant_table_calendar", "二号站辨认日期与布尔列，统计均值并按原回合核对结果", 33, 3, 1))
        cases.append(("wechat_echo_compare", "识别助手屏幕里的兼容字符回显，保留答复原字形和原收件人", 191, 29, 1))
        cases.append(("assistant_table_receipts", "四类表格任务核对即时提示，重开后按原回合领取结果", 76, 6, 1))
        cases.append(("wechat_private_notices", "迁移磁盘低空间提醒和六种私聊附件异常，核对确认、过期及撤权", 303, 33, 1))
        cases.append(("wechat_paused_outputs", "人工暂停保留新出件的稳定性观察，恢复发送仍须核实原会话", 138, 14, 1))
        cases.append(("wechat_recovery_hints", "核对群内等待人工处理和私聊重连的提示、撤权与失败归档", 91, 18, 1))
    return cases


def exercise(binary, root, *, include_all=False):
    """Use a new directory for each scenario, sharing only the executable."""
    if not __debug__:
        raise RuntimeError("验收时请勿使用 -O")
    print("仅使用合成消息和临时目录，不会打开已有会话。")
    results = {}
    cases = scenario_cases(include_all)
    total = sum(case[-1] for case in cases)
    completed = 0
    for name, title, count, processes, groups in cases:
        number = str(completed + 1) if groups == 1 else f"{completed + 1}-{completed + groups}"
        print(f"\n[{number}/{total}] {title}", flush=True)
        work = root / name
        work.mkdir()
        large = name == "orca_tool_large"
        case = import_module("orca_tool" if large else name)
        if Path(case.__file__).resolve().parent != Path(__file__).resolve().parent:
            raise RuntimeError("示例来源不符合预期")
        result = case.exercise(binary, work, large=True) if large else case.exercise(binary, work)
        if name in {"resume", "upload_resume"}:
            result = result["events"], result["processes"]
        elif name == "pair_retry":
            result = sum(result), len(result)
        if result != (count, processes):
            raise RuntimeError(f"{title} 次数不一致 {result}")
        results[name] = dict(events=result[0], sessions=result[1])
        completed += groups
        if include_all:
            results[name]["groups"] = groups
        print(f"已通过 {count} 次交互，启动 {processes} 个会话进程。")
    summary = dict(events=sum(v["events"] for v in results.values()),
                   sessions=sum(v["sessions"] for v in results.values()), cases=results)
    if include_all:
        summary["groups"] = completed
    return summary


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--all", action="store_true", help="运行全部三区场景，包含助手、迁移、断点恢复、发送失败和多站验收")
    parser.add_argument("--json", action="store_true", help="向标准输出写入汇总 JSON，过程写入标准错误")
    args = parser.parse_args()
    with redirect_stdout(sys.stderr if args.json else sys.stdout):
        with tempfile.TemporaryDirectory(prefix="three-zones-") as tmp:
            root = Path(tmp).resolve()
            binary = root / ("station.exe" if os.name == "nt" else "station")
            build(binary)
            result = exercise(binary, root, include_all=args.all)
        prefix = f"{result['groups']} 组" if args.all else ""
        print(f"\n{prefix}全部通过。{result['events']} 次交互，{result['sessions']} 个会话进程。临时目录已清理。")
    if args.json:
        print(json.dumps(result, sort_keys=True))


if __name__ == "__main__":
    for stream in (sys.stdout, sys.stderr):
        if not stream.isatty():
            stream.reconfigure(encoding="utf-8")
    main()

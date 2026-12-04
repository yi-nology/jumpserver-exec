"""jms-exec-ops — Octop skill plugin (kind=skill).

Skill plugins do not register callable tools. They declare a directory with
ctx.skills(...); on agent start Octop syncs each skills/<name>/SKILL.md into
the agent workspace under skills/.
"""

from __future__ import annotations

from octop_harness.plugins import PluginContext


def setup(ctx: PluginContext) -> None:
    # Path is relative to the plugin root; the build script copies this repo's
    # skills/ directory next to plugin.yaml.
    ctx.skills("skills")
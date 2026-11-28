import json
from typing import Any, Optional, Dict, Callable
from ..arm import OctoArmWorker, ArmConfig
from ..protocol import NervousEnvelope
from ..substrate import SubstrateClient


class MSAgentFrameworkArmAdapter(OctoArmWorker):
    """
    Wraps a Microsoft Agent Framework workflow or multi-agent orchestration team
    as an Octpex Level 3 Octo-Arm worker pod.
    """

    def __init__(
        self,
        config: ArmConfig,
        agent_run_fn: Callable[[Dict[str, Any]], Any],
        max_rounds: int = 3,
        substrate: Optional[SubstrateClient] = None,
    ):
        super().__init__(config, substrate)
        self.agent_run_fn = agent_run_fn
        self.max_rounds = max_rounds

    def act(self, envelope: NervousEnvelope, critique: Optional[str] = None) -> str:
        run_context: Dict[str, Any] = {
            "task": envelope.parameters,
            "session_id": envelope.session_id,
            "max_rounds": self.max_rounds,
        }
        if critique:
            run_context["critic_guidance"] = critique

        # Inject substrate artifacts if present
        if self.substrate and envelope.substrate_refs:
            for ref in envelope.substrate_refs:
                try:
                    data, _ = self.substrate.get_artifact(ref.uri)
                    run_context["shared_artifact"] = data.decode("utf-8")
                except Exception:
                    pass

        result = self.agent_run_fn(run_context)
        if isinstance(result, (dict, list)):
            return json.dumps(result)
        return str(result)

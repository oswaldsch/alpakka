package supervisor

import (
	"strconv"
	"strings"

	"github.com/oswaldsch/alpakka/internal/config"
)

func Args(rt config.Runtime, port int) []string {
	args := []string{
		"--model", rt.ModelPath,
		"--alias", rt.Model,
		"--host", "127.0.0.1",
		"--port", strconv.Itoa(port),
		"--no-webui",
		// libllama maps INFO to trace (4), so the fit check's "offloaded N/M layers" line prints from -lv 4; 5 adds every request and response body
		"-lv", strconv.Itoa(rt.LogVerbosity),

		// llama.cpp only honors chat_template_kwargs on the jinja path, which reasoning_effort needs
		"--jinja",

		"--parallel", strconv.Itoa(rt.Parallel),
		"-c", strconv.Itoa(rt.NumCtx),
	}

	// llama.cpp's --fit quietly shrinks context and offload to fit, so it is off unless fit_target is set
	if rt.FitTarget != "" {
		args = append(args, "--fit", "on", "--fit-target", rt.FitTarget)
	} else {
		args = append(args, "--fit", "off", "-ngl", strconv.Itoa(rt.NumGPU))
	}

	if rt.Embedding {
		args = append(args, "--embeddings")
	}
	if rt.Pooling != "" {
		args = append(args, "--pooling", rt.Pooling)
	}

	if rt.FlashAttn != "" {
		args = append(args, "--flash-attn", rt.FlashAttn)
	}
	if rt.CacheTypeK != "" {
		args = append(args, "--cache-type-k", rt.CacheTypeK)
	}
	if rt.CacheTypeV != "" {
		args = append(args, "--cache-type-v", rt.CacheTypeV)
	}

	if rt.CacheTypeKDraft != "" {
		args = append(args, "--cache-type-k-draft", rt.CacheTypeKDraft)
	}
	if rt.CacheTypeVDraft != "" {
		args = append(args, "--cache-type-v-draft", rt.CacheTypeVDraft)
	}
	if rt.NumBatch > 0 {
		args = append(args, "--batch-size", strconv.Itoa(rt.NumBatch))
	}
	if rt.NumUBatch > 0 {
		args = append(args, "--ubatch-size", strconv.Itoa(rt.NumUBatch))
	}
	if rt.LoadMode != "" {
		args = append(args, "--load-mode", rt.LoadMode)
	}

	if rt.NumCPUMoE > 0 {
		args = append(args, "--n-cpu-moe", strconv.Itoa(rt.NumCPUMoE))
	}
	// llama.cpp keeps only the last --override-tensor, so join the values into one flag
	if rt.OverrideTensor != "" {
		args = append(args, "--override-tensor", rt.OverrideTensor)
	}
	// llama.cpp treats each rpc endpoint as a device for the default layer split, so no --split-mode
	if rt.RPCServers != "" {
		args = append(args, "--rpc", rt.RPCServers)
	}

	if rt.Device != "" {
		args = append(args, "--device", rt.Device)
	}
	if rt.TensorSplit != "" {
		args = append(args, "--tensor-split", rt.TensorSplit)
	}
	if rt.SplitMode != "" {
		args = append(args, "--split-mode", rt.SplitMode)
	}
	if rt.MainGPU >= 0 {
		args = append(args, "--main-gpu", strconv.Itoa(rt.MainGPU))
	}
	if rt.NoKVOffload {
		args = append(args, "--no-kv-offload")
	}

	if rt.SpecType != "" {
		args = append(args, "--spec-type", rt.SpecType)
		if rt.SpecDraftNMax > 0 {
			args = append(args, "--spec-draft-n-max", strconv.Itoa(rt.SpecDraftNMax))
		}
		if rt.SpecDraftNMin > 0 {
			args = append(args, "--spec-draft-n-min", strconv.Itoa(rt.SpecDraftNMin))
		}
		if rt.SpecDraftNUBatch > 0 {
			args = append(args, "--spec-draft-n-ubatch", strconv.Itoa(rt.SpecDraftNUBatch))
		}
		if rt.SpecDraftSampling != "" {
			args = append(args, "--spec-draft-sampling", rt.SpecDraftSampling)
		}
		if rt.SpecDraftModel != "" {
			args = append(args, "--spec-draft-model", rt.SpecDraftModel)
		}
	}

	if rt.ProjectorPath != "" {
		args = append(args, "--mmproj", rt.ProjectorPath)
	} else {
		args = append(args, "--no-mmproj")
	}

	if rt.ExtraArgs != "" {
		args = append(args, strings.Split(rt.ExtraArgs, "\n")...)
	}

	return args
}

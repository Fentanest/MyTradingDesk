"use client";

import { screenText } from "@/lib/api/client";
import { useCallback, useState } from "react";
import { Upload, FileText, AlertCircle, Check } from "@/generated/frontend-shared/ui/icons";
import { cn } from "@/lib/utils";

interface FileDropZoneProps {
  onFileSelect: (file: File, content: string) => void;
  className?: string;
}

export function FileDropZone({
  onFileSelect,
  className,
}: FileDropZoneProps) {
  const [isDragging, setIsDragging] = useState(false);
  const [isLoading, setIsLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [selectedFile, setSelectedFile] = useState<string | null>(null);

  const handleFile = useCallback(
    async (file: File) => {
      // 확장자 검증
      if (!file.name.match(/\.(yaml|yml|kis\.yaml)$/i)) {
        setError("YAML 파일만 업로드할 수 있습니다 (.yaml, .yml)");
        return;
      }

      setError(null);
      setIsLoading(true);
      setSelectedFile(file.name);

      try {
        // 파일 내용 읽기
        const content = await file.text();

        // 기본 YAML 구조 검증
        if (!content.includes("strategy:") && !content.includes("metadata:")) {
          setError("유효한 전략 YAML 파일이 아닙니다");
          return;
        }

        onFileSelect(file, content);
      } catch (e) {
        setError(screenText(e instanceof Error ? e.message : "", "파일 처리 실패"));
      } finally {
        setIsLoading(false);
      }
    },
    [onFileSelect]
  );

  const handleDrop = useCallback(
    (e: React.DragEvent) => {
      e.preventDefault();
      setIsDragging(false);

      const file = e.dataTransfer.files[0];
      if (file) {
        handleFile(file);
      }
    },
    [handleFile]
  );

  const handleDragOver = useCallback((e: React.DragEvent) => {
    e.preventDefault();
    setIsDragging(true);
  }, []);

  const handleDragLeave = useCallback((e: React.DragEvent) => {
    e.preventDefault();
    setIsDragging(false);
  }, []);

  const handleInputChange = useCallback(
    (e: React.ChangeEvent<HTMLInputElement>) => {
      const file = e.target.files?.[0];
      if (file) {
        handleFile(file);
      }
    },
    [handleFile]
  );

  return (
    <div
      onDrop={handleDrop}
      onDragOver={handleDragOver}
      onDragLeave={handleDragLeave}
      className={cn(
        "relative border-2 border-dashed rounded-xl p-8 transition-all",
        isDragging
          ? "border-primary bg-primary/5"
          : "border-slate-300 hover:border-slate-400",
        isLoading && "opacity-50 pointer-events-none",
        className
      )}
    >
      <input
        type="file"
        accept=".yaml,.yml"
        onChange={handleInputChange}
        className="absolute inset-0 w-full h-full opacity-0 cursor-pointer"
        disabled={isLoading}
      />

      <div className="flex flex-col items-center text-center">
        {isLoading ? (
          <>
            <div className="w-12 h-12 rounded-full bg-primary/10 flex items-center justify-center mb-4 animate-pulse">
              <FileText className="w-6 h-6 text-primary" />
            </div>
            <p className="text-slate-600">
              로드 중... <span className="font-mono">{selectedFile}</span>
            </p>
          </>
        ) : error ? (
          <>
            <div className="w-12 h-12 rounded-full bg-[color-mix(in_srgb,var(--ds-danger)_14%,var(--ds-surface))] flex items-center justify-center mb-4">
              <AlertCircle className="w-6 h-6 text-[var(--ds-danger)]" />
            </div>
            <p className="text-[var(--ds-ink)] mb-2">{error}</p>
            <p className="text-sm text-slate-500">다시 시도하세요</p>
          </>
        ) : selectedFile ? (
          <>
            <div className="w-12 h-12 rounded-full bg-[color-mix(in_srgb,var(--ds-success)_14%,var(--ds-surface))] flex items-center justify-center mb-4">
              <Check className="w-6 h-6 text-[var(--ds-success)]" />
            </div>
            <p className="text-[var(--ds-ink)] font-medium mb-1">
              파일 로드 완료
            </p>
            <p className="text-sm text-slate-500 font-mono">{selectedFile}</p>
          </>
        ) : (
          <>
            <div className="w-12 h-12 rounded-full bg-slate-100 flex items-center justify-center mb-4">
              <Upload className="w-6 h-6 text-slate-500" />
            </div>
            <p className="text-slate-700 font-medium mb-1">
              .kis.yaml 파일을 드래그하거나 클릭하여 선택
            </p>
            <p className="text-sm text-slate-500">
              전략 파일을 업로드하면 자동으로 로드됩니다
            </p>
          </>
        )}
      </div>
    </div>
  );
}

export default FileDropZone;

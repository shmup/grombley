document.addEventListener("DOMContentLoaded", () => {
  const dropArea = document.getElementById("drop-area");
  const fileInputField = document.getElementById("file-input");
  const centerText = document.getElementById("center-text");
  const spinner = document.getElementById("spinner");

  function ready() {
    centerText.style.display = "block";
    spinner.style.display = "none";
  }

  function busy() {
    centerText.style.display = "none";
    spinner.style.display = "block";
  }

  document.getElementById("browse").addEventListener("click", (e) => {
    fileInputField.click();
  });

  fileInputField.addEventListener("change", (e) => {
    handleFiles(Array.from(fileInputField.files));
  });

  dropArea.addEventListener("dragover", (e) => {
    e.preventDefault();
    dropArea.classList.add("drag-over");
  });

  dropArea.addEventListener("dragleave", () => {
    dropArea.classList.remove("drag-over");
  });

  dropArea.addEventListener("drop", (e) => {
    e.preventDefault();
    dropArea.classList.remove("drag-over");

    handleFiles(Array.from(e.dataTransfer.files));
  });

  document.addEventListener("paste", (event) => {
    const clipboardData = event.clipboardData || window.clipboardData;

    // handle image
    const imageItem = Array.from(clipboardData.items).find((item) =>
      item.type.includes("image")
    );
    if (imageItem) {
      handleFileUpload(imageItem.getAsFile());
    }

    // handle url
    const text = clipboardData.getData("text");
    if (text.startsWith("http://") || text.startsWith("https://")) {
      handleURLUpload(text);
    }
  });

  function handleError(errorText) {
    const error = document.getElementById("error");
    error.textContent = `⚠ ${errorText}`;
    error.style.visibility = "visible";

    console.error("something goofed:", errorText);
  }

  async function handleResponse(response) {
    if (response.ok) {
      const result = await response.json();
      window.location.href = result.url;
    } else {
      const errorText = await response.text();
      handleError(errorText.toLowerCase());
    }
  }

  async function fetchRequest(path, options) {
    busy();
    try {
      const response = await fetch(path, options);
      handleResponse(response);
    } catch (error) {
      console.error("Error:", error);
    }
    ready();
  }

  function uploadOptions(file) {
    const formData = new FormData();
    formData.append("file", file);
    return {
      method: "POST",
      headers: {
        Accept: "application/json",
      },
      body: formData,
    };
  }

  function handleFileUpload(file) {
    fetchRequest("/upload", uploadOptions(file));
  }

  function handleFiles(files) {
    if (files.length === 1) {
      handleFileUpload(files[0]);
    } else if (files.length > 1) {
      handleGalleryUpload(files);
    }
  }

  async function handleGalleryUpload(files) {
    const names = [];
    const failures = [];

    busy();
    // one at a time, so a big drop doesn't have the server decoding it all at once
    for (const file of files) {
      try {
        const response = await fetch("/upload", uploadOptions(file));
        if (!response.ok) {
          throw new Error((await response.text()).trim().toLowerCase());
        }
        const { url } = await response.json();
        names.push(url.split("/").pop());
      } catch (error) {
        failures.push(`${file.name}: ${error.message}`);
      }
    }
    ready();

    if (names.length === 0) {
      handleError(failures.join(", "));
      return;
    }
    if (failures.length > 0) {
      alert(`skipped:\n${failures.join("\n")}`);
    }
    window.location.href = `/g/${names.join(",")}`;
  }

  async function handleURLUpload(url) {
    fetchRequest("/url", {
      method: "POST",
      headers: {
        Accept: "application/json",
        "Content-Type": "application/json",
      },
      body: JSON.stringify({ url: url }),
    });
  }
});
